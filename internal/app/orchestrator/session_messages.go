package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	requestreceipt "github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
)

const messageTextLimit = 100_000

type Message = outboxsvc.Message

type messageSource = outboxsvc.MessageSource

const ScopeMessages = outboxsvc.ScopeMessages

// Relay types one session's message into another's composer — once per
// Idempotency-Key.
//
// What the caller's context decides is how long this call waits for the
// answer. It does not decide whether the message is typed: past the commit
// below, the intent is durable and the effect runs on a life of its own
// (effects.go). A caller that leaves mid-flight is answered by nobody, and the
// receipt it left behind is completed all the same, so its resend gets that
// answer instead of `request_in_progress` for ever.
//
// The two lookups are deliberately different. A **source** may be named by its
// terminal id or by its conversation id, because the sender is describing
// itself and knows both. A **target** may be named only by terminal id: a
// message addressed to a conversation would follow that conversation into
// whichever tab currently holds it, and the sender meant the tab.
//
// The key used to be checked for presence and then forgotten, so a caller
// retrying a send it was unsure landed typed the message twice (G15). Now the
// key is a receipt (D03): the same key and body is the first answer again,
// the same key with a different body is refused, and the typing is an outbox
// effect recorded with the receipt — so a daemon that dies after accepting a
// message and before typing it types it after the restart, once, and a daemon
// that dies mid-typing says "unknown" rather than typing it again.
func (b *Broker) Relay(ctx context.Context, m Message, key string) (brokerstate.Relayed, error) {
	return b.relay(ctx, m, key, false)
}

// RemoteTaskNotice uses the same durable relay receipt for a machine-owned
// completion wake. Only this internal caller may address its own Session.
func (b *Broker) RemoteTaskNotice(ctx context.Context, sessionID, text, key string) (brokerstate.Relayed, error) {
	return b.relay(ctx, Message{From: sessionID, To: sessionID, Text: text}, key, true)
}

func (b *Broker) relay(ctx context.Context, m Message, key string, allowSelf bool) (brokerstate.Relayed, error) {
	return outboxsvc.Relay(ctx, b.messageRuntime(), m, key, allowSelf, messageTextLimit)
}

func (b *Broker) messageRuntime() outboxsvc.MessageRuntime {
	return outboxsvc.MessageRuntime{
		Store: b.Store, Now: b.Now, Live: b.Live,
		BotSource: func(ctx context.Context, id string) (session.Session, bool, bool) {
			bot, ok := b.RunningBot(ctx, id)
			return bot.CallerSession(id), bot.PeerRequest, ok
		},
		SessionByTerminal: b.SessionByTerminal, Choosing: b.IsChoosing,
		SourceLabel: func(source session.Session) string {
			if b.Sessions == nil {
				return ""
			}
			return b.Sessions.MessageSourceLabel(source)
		},
		CanType: b.CanType, RunRecorded: b.RunRecorded,
	}
}

func (b *Broker) typeMessage(ctx context.Context, key requestreceipt.Key, source messageSource, message brokerstate.MessageEffect, body string, review *brokerstate.Record) (brokerstate.Relayed, bool, error) {
	var recordOverride func(brokerstate.MessageEffect, ledger.Event) ([]int64, error)
	if review != nil {
		recordOverride = func(message brokerstate.MessageEffect, event ledger.Event) ([]int64, error) {
			return b.admitAssistantWorkMessage(ctx, *review, message, event, key)
		}
	}
	return b.messageRuntime().TypeMessage(ctx, key, source, message, body, recordOverride)
}

func (b *Broker) Claimed(ctx context.Context, key requestreceipt.Key, claim requestreceipt.Claim) (brokerstate.Relayed, error, bool) {
	return outboxsvc.Claimed(ctx, b.Store, key, claim)
}

type messageDelivery struct{ b *Broker }

func (d messageDelivery) SessionByTerminal(ctx context.Context, id string) (session.Session, bool) {
	return d.b.SessionByTerminal(ctx, id)
}

func (d messageDelivery) Choosing(ctx context.Context, id string) bool {
	return d.b.IsChoosing(ctx, id)
}

func (d messageDelivery) Now() time.Time { return d.b.Now() }

func (d messageDelivery) CheckRootWork(ctx context.Context, effect brokerstate.MessageEffect, row session.Session) *brokerstate.Refusal {
	return d.b.checkAssistantRootWorkMessage(ctx, effect, row)
}

func (d messageDelivery) CheckChildWork(ctx context.Context, effect brokerstate.MessageEffect, key *requestreceipt.Key, row session.Session) *brokerstate.Refusal {
	return d.b.checkAssistantWorkMessage(ctx, effect, key, row)
}

func (d messageDelivery) NoteWorkInput(ctx context.Context, effect brokerstate.MessageEffect) error {
	return d.b.noteWorkInput(ctx, effect)
}

func (d messageDelivery) CanTypeBoundWork() bool { return d.b.CanTypeBoundWork() }

func (d messageDelivery) TypeBoundWork(ctx context.Context, row session.Session, wire string, before func(context.Context, session.Session) error) error {
	return d.b.TerminalIO.TypeBoundWork(ctx, row, wire, before)
}

func (d messageDelivery) TypeLine(ctx context.Context, terminal, wire string) error {
	return d.b.TypeLine(ctx, terminal, wire)
}

// Identity is the answer to whoami.
type Identity struct {
	ConversationID string
	TerminalID     string
	Assistant      string
	Complete       bool
	ObservedAt     time.Time
}

// BotTurnHasNoTerminal identifies a native Bot turn on a terminal-only route.
const BotTurnHasNoTerminal = "bot_turn_has_no_terminal"

// WhoAmI resolves a conversation id to the one terminal that proves it.
//
// The route answers five fields and nothing else — no task, no role, no secret.
// A caller asking "which tab am I" is asking about the machine; what it is
// working on is its own business and is not the broker's to hand out to
// whoever knows a conversation id.
func (b *Broker) WhoAmI(ctx context.Context, conversationID string) (Identity, error) {
	if conversationID == "" {
		return Identity{}, brokerstate.Refuse(http.StatusBadRequest, "conversation_id_required",
			"The closed query needs exactly one conversation_id.")
	}
	if !brokerstate.IsLowercaseUUID(conversationID) {
		return Identity{}, brokerstate.Refuse(http.StatusBadRequest, "conversation_id_malformed",
			"conversation_id must be one lowercase UUID.")
	}
	s, err := b.TerminalFor(ctx, conversationID, "")
	if err != nil {
		var ref brokerstate.Refusal
		if errors.As(err, &ref) && ref.Code == "conversation_not_found" {
			if _, ok := b.RunningBot(ctx, conversationID); ok {
				return Identity{}, brokerstate.Refuse(http.StatusConflict, BotTurnHasNoTerminal,
					"This Bot turn is recorded by the Bot runtime when it ends.")
			}
		}
		return Identity{}, err
	}
	return Identity{
		ConversationID: s.ConversationID,
		TerminalID:     s.ID,
		Assistant:      string(s.Assistant),
		Complete:       true,
		ObservedAt:     b.Now(),
	}, nil
}

// LiveSession resolves one live assistant conversation, including a Clawdline
// child. Notes need this identity without granting Root work ownership.
func (b *Broker) LiveSession(ctx context.Context, conversationID string) (session.Session, error) {
	if !brokerstate.IsLowercaseUUID(conversationID) {
		return session.Session{}, brokerstate.Refuse(http.StatusBadRequest, "conversation_id_malformed",
			"The conversation id must be one lowercase UUID.")
	}
	s, err := b.TerminalFor(ctx, conversationID, "")
	if err != nil {
		var r brokerstate.Refusal
		if errors.As(err, &r) && r.Code == "conversation_not_found" {
			return session.Session{}, brokerstate.Refuse(http.StatusNotFound, "session_not_found",
				"No live Session is bound to that conversation id; nothing was written.")
		}
		return session.Session{}, err
	}
	return s, nil
}

// BotCaller is a running Bot agent as the caller side of a route: a Session
// row with the Bot's conversation, assistant, folder and name and no
// terminal id. Only a conversation that no live terminal claims reaches it.
func (b *Broker) BotCaller(ctx context.Context, conversationID string) (session.Session, bool) {
	bot, ok := b.RunningBot(ctx, conversationID)
	if !ok {
		return session.Session{}, false
	}
	return bot.CallerSession(conversationID), true
}

func (b *Broker) RunningBot(ctx context.Context, conversationID string) (brokerstate.BotCaller, bool) {
	botAgent := b.botAgentFn()
	if botAgent == nil || !brokerstate.IsLowercaseUUID(conversationID) {
		return brokerstate.BotCaller{}, false
	}
	bot, ok := botAgent(ctx, conversationID)
	return bot, ok && bot.Assistant != ""
}

func (b *Broker) LiveCaller(ctx context.Context, conversationID string) (session.Session, error) {
	s, err := b.LiveSession(ctx, conversationID)
	var r brokerstate.Refusal
	if err != nil && errors.As(err, &r) && r.Code == "session_not_found" {
		if bot, ok := b.BotCaller(ctx, conversationID); ok {
			return bot, nil
		}
	}
	return s, err
}

// LiveRootCaller is LiveRootSession that also admits a running Bot agent,
// which is never a Clawdline child.
func (b *Broker) LiveRootCaller(ctx context.Context, conversationID string) (session.Session, error) {
	s, err := b.LiveRootSession(ctx, conversationID)
	var r brokerstate.Refusal
	if err != nil && errors.As(err, &r) && r.Code == "session_not_found" {
		if bot, ok := b.BotCaller(ctx, conversationID); ok {
			return bot, nil
		}
	}
	return s, err
}

// LiveRootSession additionally requires Root work ownership for to-dos and
// Board items. A child still reports completion through its task result.
func (b *Broker) LiveRootSession(ctx context.Context, conversationID string) (session.Session, error) {
	s, err := b.LiveSession(ctx, conversationID)
	if err != nil {
		return session.Session{}, err
	}
	// Only a task still running can make this terminal a child's.
	records, err := b.LiveTasks(ctx)
	if err != nil {
		return session.Session{}, err
	}
	for _, r := range records {
		if r.ChildTerminalID == s.ID && !r.State.Terminal() {
			return session.Session{}, brokerstate.Refuse(http.StatusConflict, "child_session",
				"A Clawdline child reports through its task result, not its own to-dos or Board items.")
		}
	}
	return s, nil
}

// SessionDelivery is a root's own receipt: one sentence saying this turn
// delivered something.
//
// It is deliberately weaker than a landing and says so in its own vocabulary:
// it produces the check that means "delivered, awaiting approval", never
// "landed". A finished Bot child amends its close decision through its
// authenticated task result.
type SessionDelivery struct {
	Terminal string `json:"-"`
	// Conversation is the one the receipt was bound to, which is what names
	// the Session's direct to-dos.
	Conversation    string              `json:"-"`
	Summary         string              `json:"title"`
	Close           session.ReportClose `json:"close"`
	Scope           string              `json:"scope"`
	Evidence        string              `json:"evidence"`
	At              time.Time           `json:"-"`
	Created         bool                `json:"-"`
	EvidenceSHA256  string              `json:"delivery_evidence_sha256,omitempty"`
	EvidenceCommits int                 `json:"delivery_evidence_commits,omitempty"`
}

// SessionDeliveryLanding names the commit and checkout to verify before an automatic close.
type SessionDeliveryLanding = contract.BrokerSessionDeliveryLanding

// ReportSessionDelivery records that a session's current turn delivered.
func (b *Broker) ReportSessionDelivery(ctx context.Context, terminalID, summary string) (SessionDelivery, error) {
	return b.ReportSessionDeliveryWithEvidence(ctx, terminalID, summary, "")
}

// ReportSessionDeliveryWithEvidence keeps the full document alongside the legacy sentence.
func (b *Broker) ReportSessionDeliveryWithEvidence(ctx context.Context, terminalID, summary, evidence string, landing ...SessionDeliveryLanding) (SessionDelivery, error) {
	var proof SessionDeliveryLanding
	if len(landing) > 0 {
		proof = landing[0]
	}
	return b.ReportSessionDeliveryWithClose(ctx, terminalID, summary, evidence, proof, session.EffectiveReportClose(session.ReportClose{}))
}

func (b *Broker) ReportSessionDeliveryWithClose(ctx context.Context, terminalID, summary, evidence string, proof SessionDeliveryLanding, close session.ReportClose) (SessionDelivery, error) {
	return b.ReportSessionDeliveryWithReport(ctx, terminalID, summary, evidence, proof, close, nil)
}

func (b *Broker) ReportSessionDeliveryWithReport(ctx context.Context, terminalID, summary, evidence string, proof SessionDeliveryLanding, close session.ReportClose, reportFiles []session.ReportFile) (SessionDelivery, error) {
	if close != session.EffectiveReportClose(session.ReportClose{}) && !session.ValidReportClose(close) {
		return SessionDelivery{}, brokerstate.RefuseRaw(http.StatusBadRequest, "work_close_invalid", "work_close_invalid")
	}
	checkedReports, err := session.ValidateReportFiles(reportFiles, true)
	if err != nil {
		return SessionDelivery{}, brokerstate.RefuseRaw(http.StatusBadRequest, err.Error(), err.Error())
	}
	if (proof.Commit != "" || proof.Checkout != "") && (!WorkReportCommit(proof.Commit) || !filepath.IsAbs(proof.Checkout)) {
		return SessionDelivery{}, brokerstate.RefuseRaw(http.StatusBadRequest, "work_landing_invalid", "work_landing_invalid")
	}
	var digest string
	var commits int
	if evidence != "" {
		var err error
		digest, commits, err = session.ValidateDeliveryEvidence(evidence, summary)
		if err != nil {
			return SessionDelivery{}, brokerstate.RefuseRaw(http.StatusBadRequest, err.Error(), err.Error())
		}
	}
	if terminalID == "" || strings.Contains(terminalID, "/") {
		return SessionDelivery{}, brokerstate.Refuse(http.StatusBadRequest, "bad_request",
			"The route must name one session id.")
	}
	s, ok := b.SessionByTerminal(ctx, terminalID)
	if !ok || !s.IsAssistant() {
		return SessionDelivery{}, brokerstate.RefuseRaw(http.StatusNotFound, "session_not_found",
			"No current assistant session named "+terminalID+".")
	}
	trimmed := strings.TrimSpace(summary)
	if !session.ReportTextValid(trimmed) {
		return SessionDelivery{}, brokerstate.Refuse(http.StatusBadRequest, "bad_request",
			"summary must be 1–500 characters without NUL.")
	}
	if s.ConversationID == "" {
		return SessionDelivery{}, brokerstate.Refuse(http.StatusConflict, "session_unbound",
			"The current assistant process and conversation could not be bound.")
	}
	// A terminal that is a live Clawdline child reports through its result.
	records, err := b.LiveTasks(ctx)
	if err != nil {
		return SessionDelivery{}, err
	}
	for _, r := range records {
		if r.ChildTerminalID == terminalID && !r.State.Terminal() {
			return SessionDelivery{}, brokerstate.Refuse(http.StatusConflict, "child_session",
				"A Clawdline child reports through its task result, not this route.")
		}
	}
	if !close.Unstated {
		if err := b.refuseWorkerSessionReport(ctx, s); err != nil {
			return SessionDelivery{}, err
		}
	}
	at := b.Now()
	reportID := ""
	if !close.Unstated {
		reportID = uuid.NewString()
	}
	processStart := b.ProcessStartTime(s.PID)
	if s.ExpectedStart.IsZero() {
		s.ExpectedStart = processStart
	}
	reportMeta := make([]session.ReportFile, 0, len(checkedReports))
	for _, f := range checkedReports {
		reportMeta = append(reportMeta, f.Meta())
	}
	payload, _ := json.Marshal(map[string]any{
		"report_id": reportID, "close": close, "report_files": reportMeta,
		"terminal": terminalID, "conversation": s.ConversationID,
		"assistant": string(s.Assistant), "summary": trimmed, "at": at.Unix(),
		"delivery_evidence": evidence, "delivery_evidence_sha256": digest,
		"landed_commit": proof.Commit, "landing_checkout": proof.Checkout,
		"pid": s.PID, "process_start": processStart,
	})
	push, _ := json.Marshal(brokerstate.CompletionPush{
		Terminal: terminalID, Conversation: s.ConversationID, After: at, Summary: trimmed,
		Language: b.notificationLanguage(), Tag: "session-delivery-" + terminalID,
	})
	rootDelivery := brokerstate.RootDeliveryPayload{
		Summary: trimmed, Terminal: terminalID, Conversation: s.ConversationID, At: at.Unix(), ID: reportID, Close: close, ReportFiles: reportMeta,
	}
	err = botsvc.RecordSessionDelivery(ctx, b.Store, b.ReportFilesRoot(), b.RunEffects, s, rootDelivery,
		checkedReports,
		ledger.Event{Kind: "session.delivered", Subject: terminalID, Payload: payload},
		ledger.Effect{Kind: brokerstate.EffectSessionDeliveryPush, Subject: terminalID, Payload: push})
	if err != nil {
		return SessionDelivery{}, err
	}
	// The receipt precedes the final answer. The beat releases its durable
	// push only after a fresh idle reading of this same conversation.
	return SessionDelivery{
		Terminal:       terminalID,
		Conversation:   s.ConversationID,
		Summary:        trimmed,
		Close:          close,
		Scope:          "session",
		Evidence:       "authenticated_session_delivery",
		At:             at,
		Created:        true,
		EvidenceSHA256: digest, EvidenceCommits: commits,
	}, nil
}

func quote(v string) string {
	body, _ := json.Marshal(v)
	return string(body)
}
