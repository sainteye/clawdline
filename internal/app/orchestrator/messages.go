package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	requestreceipt "github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"

	"github.com/google/uuid"
)

// One session speaking to another, and a session asking who it is.
//
// These are the two routes that make a fleet out of a list of tabs. Both are
// the machine's own — the orchestrator token, never a paired phone — because
// both put bytes into somebody's keyboard.

const messageTextLimit = 100_000

// Message is what one session sends another.
type Message struct {
	From string
	To   string
	Text string
}

// sessionMessage is the `clawdline.message` envelope, one physical line.
type sessionMessage struct {
	Protocol string        `json:"protocol"`
	Version  int           `json:"version"`
	Kind     string        `json:"kind"`
	Source   messageSource `json:"source"`
	Body     string        `json:"body"`
}

type messageSource struct {
	ID        string `json:"id"`
	Assistant string `json:"assistant"`
	Label     string `json:"label"`
}

// ScopeMessages is the receipt scope of the message route (D03).
const ScopeMessages = "orchestrator.messages"

// Relayed is a relayed message's answer, with the two facts it used to give
// one timestamp for kept apart (effects.go).
type Relayed struct {
	// AcceptedAt is when the intent became durable. From that moment the
	// message is owed whatever happens to the caller's connection.
	AcceptedAt time.Time
	// At is when the bytes were typed into the target's composer: delivered,
	// which is not read and is not acted on.
	At time.Time
	// Stage is the rung this answer reports, so a caller reads which fact it
	// has rather than inferring one from a timestamp being non-zero.
	Stage Stage
	// Replayed is true when this request had already been answered and the
	// answer is that one, returned again rather than typed again.
	Replayed bool
}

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
func (b *Broker) Relay(ctx context.Context, m Message, key string) (Relayed, error) {
	return b.relay(ctx, m, key, false)
}

// RemoteTaskNotice uses the same durable relay receipt for a machine-owned
// completion wake. Only this internal caller may address its own Session.
func (b *Broker) RemoteTaskNotice(ctx context.Context, sessionID, text, key string) (Relayed, error) {
	return b.relay(ctx, Message{From: sessionID, To: sessionID, Text: text}, key, true)
}

func (b *Broker) relay(ctx context.Context, m Message, key string, allowSelf bool) (Relayed, error) {
	if m.From == "" || m.To == "" {
		return Relayed{}, refuse(http.StatusBadRequest, "bad_request",
			"The closed body needs only from_session, to_session and 0…100000 characters of text.")
	}
	if strings.TrimSpace(m.Text) == "" {
		return Relayed{}, refuse(http.StatusBadRequest, "bad_request",
			"A session message needs text.")
	}
	if utf8.RuneCountInString(m.Text) > messageTextLimit {
		return Relayed{}, refuse(http.StatusBadRequest, "bad_request",
			"The closed body needs only from_session, to_session and 0…100000 characters of text.")
	}
	if m.From == m.To && !allowSelf {
		return Relayed{}, refuse(http.StatusConflict, "same_session",
			"A session message must go to a different session.")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return Relayed{}, refuse(http.StatusBadRequest, "bad_request", "That needs an Idempotency-Key header.")
	}

	receipt := requestreceipt.Key{Scope: ScopeMessages, Actor: "machine", Key: key}
	sum := sha256.Sum256([]byte(m.From + "\x00" + m.To + "\x00" + m.Text))
	claim, err := b.Store.ClaimReceipt(ctx, receipt, hex.EncodeToString(sum[:]), requestreceipt.Policy{}, b.now())
	if err != nil {
		return Relayed{}, storeError(err)
	}
	if answered, err, done := b.claimed(ctx, receipt, claim); done {
		return answered, err
	}
	// From here this broker holds the reservation. Every refusal before the
	// intent is recorded gives it back: nothing happened, and a resend once
	// the target is there is still the first delivery.
	recorded := false
	defer func() {
		if !recorded {
			_ = b.Store.ReleaseReceipt(context.WithoutCancel(ctx), receipt)
		}
	}()

	var source session.Session
	found := 0
	for _, s := range b.Live(ctx) {
		if !s.IsAssistant() {
			continue
		}
		if s.ID == m.From || (s.ConversationID != "" && s.ConversationID == m.From) {
			source = s
			found++
		}
	}
	if found == 0 {
		if bot, ok := b.runningBot(ctx, m.From); ok {
			if bot.PeerRequest {
				return Relayed{}, refuse(http.StatusForbidden, "bot_request_relay",
					"A Bot handling another Bot's request cannot send a message to a Session.")
			}
			source, found = bot.callerSession(m.From), 1
		}
	}
	if found != 1 {
		return Relayed{}, refuse(http.StatusNotFound, "source_not_found",
			"No current assistant session has that terminal or conversation id.")
	}
	target, ok := b.sessionByTerminal(ctx, m.To)
	if !ok || !target.IsAssistant() {
		return Relayed{}, refuse(http.StatusNotFound, "target_not_found",
			"No current assistant session has that terminal id.")
	}
	// A target showing a menu would read the message as an answer to it. This
	// is the one refusal on this route that is about the far side's screen.
	if b.isChoosing(ctx, target.ID) {
		return Relayed{}, refuse(http.StatusConflict, "target_busy",
			"The target is showing a menu; typing would answer it instead of delivering the message.")
	}

	label := ""
	if b.Sessions != nil && source.ID != "" {
		label = b.Sessions.MessageSourceLabel(source)
	}
	if label == "" {
		label = source.Label
	}
	if label == "" {
		label = source.ID
	}
	// Keep the existing envelope readable by older versions. Its opaque
	// source id now distinguishes a conversation from a reusable terminal.
	sourceID := source.ID
	if source.ConversationID != "" {
		sourceID = session.MessageConversationPrefix + source.ConversationID
	}
	from := source.ID
	if from == "" {
		from = sourceID
	}
	answer, ok, err := b.typeMessage(ctx, receipt, messageSource{ID: sourceID, Assistant: string(source.Assistant), Label: label},
		messageEffect{Source: from, Target: target.ID}, m.Text, nil)
	recorded = ok
	return answer, err
}

// typeMessage records one envelope's intent under its receipt and runs the
// typing effect. recorded reports whether the intent became durable: before
// that, the caller still holds the reservation and gives it back.
func (b *Broker) typeMessage(ctx context.Context, receipt requestreceipt.Key, source messageSource, message messageEffect, body string, review *Record) (Relayed, bool, error) {
	encoded, err := json.Marshal(sessionMessage{
		Protocol: "clawdline.message",
		Version:  1,
		Kind:     "session_message",
		Source:   source,
		Body:     body,
	})
	if err != nil || strings.ContainsAny(string(encoded), "\n\r") {
		return Relayed{}, false, refuse(http.StatusInternalServerError, "encoding_failed",
			"The session message could not be encoded safely.")
	}
	if !b.canType() {
		return Relayed{}, false, refuse(http.StatusBadGateway, "delivery_failed",
			"this daemon cannot type into a terminal")
	}
	acceptedAt := b.now()
	message.Accepted = acceptedAt.Unix()
	message.Wire = "<clawdline-message>" + string(encoded) + "</clawdline-message>"
	accepted, _ := json.Marshal(map[string]any{"from": message.Source, "key": receipt.Key, "stage": string(StageAccepted)})
	event := ledger.Event{Kind: "session.message.accepted", Subject: message.Target, Payload: accepted}
	var ids []int64
	if review != nil {
		ids, err = b.admitAssistantWorkMessage(ctx, *review, message, event, receipt)
	} else {
		payload, _ := json.Marshal(message)
		ids, err = b.Store.RecordIntent(ctx, []ledger.Event{event},
			[]ledger.Effect{{Kind: EffectMessage, Subject: message.Target, Payload: payload, Receipt: &receipt}})
		if err != nil {
			err = storeError(err)
		}
	}
	if err != nil {
		return Relayed{}, false, err
	}
	results := b.runRecorded(ctx, ids)
	if len(results) != 1 || results[0].answer == nil {
		return Relayed{}, true, unsettled(acceptedAt, results)
	}
	answer, err := relayedOf(*results[0].answer, false)
	return answer, true, err
}

// unsettled is the answer to a request whose intent is durable and whose
// effect did not settle inside this call — the store would not let the effect
// start, or another holder has it. It is deliberately not a 5xx: nothing was
// lost, the beat settles the row (RecoverEffects), and the same key asked
// again gets the real answer.
//
// The cause is read with errors.Is off the typed error the effect carried
// back, never by looking at `outcome`, which is prose for a person.
func unsettled(acceptedAt time.Time, results []effectResult) error {
	var cause error
	if len(results) == 1 {
		cause = results[0].err
	}
	if errors.Is(cause, ErrEffectInsideWrite) {
		// A bug in this daemon, not a thing to retry into.
		return refuse(http.StatusInternalServerError, "effect_inside_write",
			"The message was accepted and this daemon tried to type it while holding the store's write right; "+
				"it was refused. The message is still owed and will be typed by the next pass.")
	}
	extra := map[string]any{"retry_after": 1, "stage": string(StageAccepted), "accepted_at": acceptedAt.Unix()}
	if cause != nil && !errors.Is(cause, ledger.ErrEffectTaken) {
		extra["cause"] = cause.Error()
	}
	return refuseWith(http.StatusConflict, "request_in_progress",
		"The message was accepted and is durable; whether it has reached the target's composer is not settled "+
			"here. Ask again under the same Idempotency-Key for its answer.", extra)
}

// claimed answers a request whose receipt says it is not new, and done is
// false only for a new one.
func (b *Broker) claimed(ctx context.Context, receipt requestreceipt.Key, claim requestreceipt.Claim) (Relayed, error, bool) {
	switch claim.Outcome {
	case requestreceipt.New:
		return Relayed{}, nil, false
	case requestreceipt.Replay:
		r, err := relayedOf(claim.Answer, true)
		return r, err, true
	case requestreceipt.Mismatch:
		return Relayed{}, refuse(http.StatusConflict, "idempotency_key_reused",
			"This Idempotency-Key was already used for a different request; nothing was done. Use a new key."), true
	case requestreceipt.Pending:
		return Relayed{}, refuseWith(http.StatusConflict, "request_in_progress",
			"The same request is being carried out now; ask again for its answer.",
			map[string]any{"retry_after": retrySeconds(claim.RetryAfter)}), true
	case requestreceipt.Expired:
		return Relayed{}, refuse(http.StatusConflict, "receipt_expired",
			"This Idempotency-Key's window has passed. The request was answered once and is not carried out "+
				"again; send it under a new key if it is still wanted."), true
	case requestreceipt.Full:
		return Relayed{}, refuseWith(http.StatusTooManyRequests, "receipts_full",
			"This route holds as many answered requests as it keeps inside their window; nothing was done.",
			map[string]any{"retry_after": retrySeconds(claim.RetryAfter)}), true
	case requestreceipt.Orphaned:
		unknown := refusalAnswer(refuse(http.StatusConflict, "request_outcome_unknown",
			"The daemon stopped while this request was being carried out, so whether it took effect is "+
				"unknown. It was not repeated; look before asking again under a new key."))
		if err := b.Store.CompleteReceipt(ctx, receipt, *unknown); err != nil {
			return Relayed{}, storeError(err), true
		}
		r, err := relayedOf(*unknown, false)
		return r, err, true
	}
	return Relayed{}, refuse(http.StatusInternalServerError, "receipt_unreadable", "The request's receipt said nothing this broker knows."), true
}

// relayedOf is a receipt's answer said again.
func relayedOf(a requestreceipt.Answer, replayed bool) (Relayed, error) {
	if a.Status == http.StatusOK {
		var m messageAnswer
		if err := json.Unmarshal(a.Body, &m); err != nil {
			return Relayed{}, refuseRaw(http.StatusInternalServerError, "receipt_unreadable", err.Error())
		}
		out := Relayed{At: time.Unix(m.At, 0), Stage: Stage(m.Stage), Replayed: replayed}
		if m.Accepted > 0 {
			out.AcceptedAt = time.Unix(m.Accepted, 0)
		}
		if out.Stage == "" {
			out.Stage = StageDelivered
		}
		return out, nil
	}
	var r storedRefusal
	if err := json.Unmarshal(a.Body, &r); err != nil {
		return Relayed{}, refuseRaw(http.StatusInternalServerError, "receipt_unreadable", err.Error())
	}
	return Relayed{}, Refusal{Status: a.Status, Code: r.Code, Message: r.Message, RawMessage: true, Extra: r.Extra}
}

func retrySeconds(d time.Duration) int {
	s := int((d + time.Second - 1) / time.Second)
	if s < 1 {
		return 1
	}
	return s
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
		return Identity{}, refuse(http.StatusBadRequest, "conversation_id_required",
			"The closed query needs exactly one conversation_id.")
	}
	if !isLowercaseUUID(conversationID) {
		return Identity{}, refuse(http.StatusBadRequest, "conversation_id_malformed",
			"conversation_id must be one lowercase UUID.")
	}
	s, err := b.terminalFor(ctx, conversationID, "")
	if err != nil {
		var ref Refusal
		if errors.As(err, &ref) && ref.Code == "conversation_not_found" {
			if _, ok := b.runningBot(ctx, conversationID); ok {
				return Identity{}, refuse(http.StatusConflict, BotTurnHasNoTerminal,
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
		ObservedAt:     b.now(),
	}, nil
}

// LiveSession resolves one live assistant conversation, including a Clawdline
// child. Notes need this identity without granting Root work ownership.
func (b *Broker) LiveSession(ctx context.Context, conversationID string) (session.Session, error) {
	if !isLowercaseUUID(conversationID) {
		return session.Session{}, refuse(http.StatusBadRequest, "conversation_id_malformed",
			"The conversation id must be one lowercase UUID.")
	}
	s, err := b.terminalFor(ctx, conversationID, "")
	if err != nil {
		var r Refusal
		if errors.As(err, &r) && r.Code == "conversation_not_found" {
			return session.Session{}, refuse(http.StatusNotFound, "session_not_found",
				"No live Session is bound to that conversation id; nothing was written.")
		}
		return session.Session{}, err
	}
	return s, nil
}

// BotCaller is the Bot whose own agent runs under a conversation id. It has
// no terminal: a route may accept it as a caller, never type into it.
type BotCaller struct {
	Key         pa.BotKey
	Name        string
	Assistant   string
	Directory   string
	PeerRequest bool
	// Fence, TurnID, and TurnAlive bind a Bot agent caller to the exact turn
	// that opened its native session, so a late request cannot borrow a later
	// turn's authority after a turn switch.
	Fence     pa.Fence
	TurnID    string
	TurnAlive func() bool
	// Dispatch is the running turn's own dispatch_work: `clawdline dispatch`
	// from the Bot's agent goes through the same admission, receipt and
	// chat link as the tool call. Nil: the turn has no dispatch tool.
	Dispatch func(ctx context.Context, id, title, brief string, claims []string, persona string) (pa.WorkLink, error)
}

// botCaller is a running Bot agent as the caller side of a route: a Session
// row with the Bot's conversation, assistant, folder and name and no
// terminal id. Only a conversation that no live terminal claims reaches it.
func (b *Broker) botCaller(ctx context.Context, conversationID string) (session.Session, bool) {
	bot, ok := b.runningBot(ctx, conversationID)
	if !ok {
		return session.Session{}, false
	}
	return bot.callerSession(conversationID), true
}

func (b *Broker) runningBot(ctx context.Context, conversationID string) (BotCaller, bool) {
	botAgent := b.botAgentFn()
	if botAgent == nil || !isLowercaseUUID(conversationID) {
		return BotCaller{}, false
	}
	bot, ok := botAgent(ctx, conversationID)
	return bot, ok && bot.Assistant != ""
}

func (bot BotCaller) callerSession(conversationID string) session.Session {
	return session.Session{ConversationID: conversationID, Assistant: session.Assistant(bot.Assistant),
		CWD: bot.Directory, Label: bot.Name}
}

// LiveCaller is LiveSession for the side of a route that only says who is
// asking: a live Session, or a Bot whose agent is running a turn under that
// conversation. The Bot's row has no terminal id, so a route that must type
// into the caller or hand it a tab keeps using LiveSession.
func (b *Broker) LiveCaller(ctx context.Context, conversationID string) (session.Session, error) {
	s, err := b.LiveSession(ctx, conversationID)
	var r Refusal
	if err != nil && errors.As(err, &r) && r.Code == "session_not_found" {
		if bot, ok := b.botCaller(ctx, conversationID); ok {
			return bot, nil
		}
	}
	return s, err
}

// LiveRootCaller is LiveRootSession that also admits a running Bot agent,
// which is never a Clawdline child.
func (b *Broker) LiveRootCaller(ctx context.Context, conversationID string) (session.Session, error) {
	s, err := b.LiveRootSession(ctx, conversationID)
	var r Refusal
	if err != nil && errors.As(err, &r) && r.Code == "session_not_found" {
		if bot, ok := b.botCaller(ctx, conversationID); ok {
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
	records, err := b.liveTasks(ctx)
	if err != nil {
		return session.Session{}, err
	}
	for _, r := range records {
		if r.ChildTerminalID == s.ID && !r.State.Terminal() {
			return session.Session{}, refuse(http.StatusConflict, "child_session",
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
		return SessionDelivery{}, refuseRaw(http.StatusBadRequest, "work_close_invalid", "work_close_invalid")
	}
	checkedReports, err := session.ValidateReportFiles(reportFiles, true)
	if err != nil {
		return SessionDelivery{}, refuseRaw(http.StatusBadRequest, err.Error(), err.Error())
	}
	if (proof.Commit != "" || proof.Checkout != "") && (!WorkReportCommit(proof.Commit) || !filepath.IsAbs(proof.Checkout)) {
		return SessionDelivery{}, refuseRaw(http.StatusBadRequest, "work_landing_invalid", "work_landing_invalid")
	}
	var digest string
	var commits int
	if evidence != "" {
		var err error
		digest, commits, err = session.ValidateDeliveryEvidence(evidence, summary)
		if err != nil {
			return SessionDelivery{}, refuseRaw(http.StatusBadRequest, err.Error(), err.Error())
		}
	}
	if terminalID == "" || strings.Contains(terminalID, "/") {
		return SessionDelivery{}, refuse(http.StatusBadRequest, "bad_request",
			"The route must name one session id.")
	}
	s, ok := b.sessionByTerminal(ctx, terminalID)
	if !ok || !s.IsAssistant() {
		return SessionDelivery{}, refuseRaw(http.StatusNotFound, "session_not_found",
			"No current assistant session named "+terminalID+".")
	}
	trimmed := strings.TrimSpace(summary)
	if !session.ReportTextValid(trimmed) {
		return SessionDelivery{}, refuse(http.StatusBadRequest, "bad_request",
			"summary must be 1–500 characters without NUL.")
	}
	if s.ConversationID == "" {
		return SessionDelivery{}, refuse(http.StatusConflict, "session_unbound",
			"The current assistant process and conversation could not be bound.")
	}
	// A terminal that is a live Clawdline child reports through its result.
	records, err := b.liveTasks(ctx)
	if err != nil {
		return SessionDelivery{}, err
	}
	for _, r := range records {
		if r.ChildTerminalID == terminalID && !r.State.Terminal() {
			return SessionDelivery{}, refuse(http.StatusConflict, "child_session",
				"A Clawdline child reports through its task result, not this route.")
		}
	}
	if !close.Unstated {
		if err := b.refuseWorkerSessionReport(ctx, s); err != nil {
			return SessionDelivery{}, err
		}
	}
	at := b.now()
	reportID := ""
	if !close.Unstated {
		reportID = uuid.NewString()
	}
	processStart := b.processStartTime(s.PID)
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
	push, _ := json.Marshal(completionPush{
		Terminal: terminalID, Conversation: s.ConversationID, After: at, Summary: trimmed,
		Language: b.notificationLanguage(), Tag: "session-delivery-" + terminalID,
	})
	err = b.recordSessionDelivery(ctx, s, rootDeliveryPayload{
		Summary: trimmed, Terminal: terminalID, Conversation: s.ConversationID, At: at.Unix(), ID: reportID, Close: close, ReportFiles: reportMeta},
		checkedReports,
		ledger.Event{Kind: "session.delivered", Subject: terminalID, Payload: payload},
		ledger.Effect{Kind: EffectSessionDeliveryPush, Subject: terminalID, Payload: push})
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

func isLowercaseUUID(v string) bool {
	if len(v) != 36 {
		return false
	}
	want := []int{8, 4, 4, 4, 12}
	groups := strings.Split(v, "-")
	if len(groups) != len(want) {
		return false
	}
	for i, g := range groups {
		if len(g) != want[i] {
			return false
		}
		for _, r := range g {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
				return false
			}
		}
	}
	return true
}

func quote(v string) string {
	body, _ := json.Marshal(v)
	return string(body)
}
