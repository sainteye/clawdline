package outboxsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	requestreceipt "github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/terminal"
)

const EffectMessage = "session.message"

type ReceiptStore interface {
	ClaimReceipt(context.Context, requestreceipt.Key, string, requestreceipt.Policy, time.Time) (requestreceipt.Claim, error)
	ReleaseReceipt(context.Context, requestreceipt.Key) error
	CompleteReceipt(context.Context, requestreceipt.Key, requestreceipt.Answer) error
}

type IntentRecorder interface {
	RecordIntent(context.Context, []ledger.Event, []ledger.Effect) ([]int64, error)
}

type MessageStore struct {
	Receipts ReceiptStore
	Outbox   IntentRecorder
}

// MessageRuntime provides the receipt store and the session lookup needed to
// admit a message and run its durable typing effect.
type MessageRuntime struct {
	Store             MessageStore
	Now               func() time.Time
	Live              func(context.Context) []session.Session
	BotSource         func(context.Context, string) (source session.Session, peer, ok bool)
	SessionByTerminal func(context.Context, string) (session.Session, bool)
	Choosing          func(context.Context, string) bool
	SourceLabel       func(session.Session) string
	CanType           func() bool
	RunRecorded       func(context.Context, []int64) []Result
}

// MessageDelivery is the terminal and work-input boundary of the typing effect.
type MessageDelivery interface {
	SessionByTerminal(context.Context, string) (session.Session, bool)
	Choosing(context.Context, string) bool
	CheckRootWork(context.Context, MessageEffect, session.Session) *model.Refusal
	CheckChildWork(context.Context, MessageEffect, *receipt.Key, session.Session) *model.Refusal
	NoteWorkInput(context.Context, MessageEffect) error
	CanTypeBoundWork() bool
	TypeBoundWork(context.Context, session.Session, string, func(context.Context, session.Session) error) error
	TypeLine(context.Context, string, string) error
	Now() time.Time
}

// Message is what one session sends another.
type Message struct {
	From string
	To   string
	Text string
}

// SessionMessage is the `clawdline.message` envelope, one physical line.
type SessionMessage struct {
	Protocol string        `json:"protocol"`
	Version  int           `json:"version"`
	Kind     string        `json:"kind"`
	Source   MessageSource `json:"source"`
	Body     string        `json:"body"`
}

type MessageSource struct {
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

func Relay(ctx context.Context, rt MessageRuntime, m Message, key string, allowSelf bool, textLimit int) (Relayed, error) {
	if m.From == "" || m.To == "" {
		return Relayed{}, model.Refuse(http.StatusBadRequest, "bad_request",
			"The closed body needs only from_session, to_session and 0…100000 characters of text.")
	}
	if strings.TrimSpace(m.Text) == "" {
		return Relayed{}, model.Refuse(http.StatusBadRequest, "bad_request",
			"A session message needs text.")
	}
	if utf8.RuneCountInString(m.Text) > textLimit {
		return Relayed{}, model.Refuse(http.StatusBadRequest, "bad_request",
			"The closed body needs only from_session, to_session and 0…100000 characters of text.")
	}
	if m.From == m.To && !allowSelf {
		return Relayed{}, model.Refuse(http.StatusConflict, "same_session",
			"A session message must go to a different session.")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return Relayed{}, model.Refuse(http.StatusBadRequest, "bad_request", "That needs an Idempotency-Key header.")
	}

	receipt := requestreceipt.Key{Scope: ScopeMessages, Actor: "machine", Key: key}
	sum := sha256.Sum256([]byte(m.From + "\x00" + m.To + "\x00" + m.Text))
	claim, err := rt.Store.Receipts.ClaimReceipt(ctx, receipt, hex.EncodeToString(sum[:]), requestreceipt.Policy{}, rt.Now())
	if err != nil {
		return Relayed{}, model.StoreError(err)
	}
	if answered, err, done := Claimed(ctx, rt.Store.Receipts, receipt, claim); done {
		return answered, err
	}
	// From here this broker holds the reservation. Every refusal before the
	// intent is recorded gives it back: nothing happened, and a resend once
	// the target is there is still the first delivery.
	recorded := false
	defer func() {
		if !recorded {
			_ = rt.Store.Receipts.ReleaseReceipt(context.WithoutCancel(ctx), receipt)
		}
	}()

	var source session.Session
	found := 0
	for _, s := range rt.Live(ctx) {
		if !s.IsAssistant() {
			continue
		}
		if s.ID == m.From || (s.ConversationID != "" && s.ConversationID == m.From) {
			source = s
			found++
		}
	}
	if found == 0 {
		if row, peer, ok := rt.BotSource(ctx, m.From); ok {
			if peer {
				return Relayed{}, model.Refuse(http.StatusForbidden, "bot_request_relay",
					"A Bot handling another Bot's request cannot send a message to a Session.")
			}
			source, found = row, 1
		}
	}
	if found != 1 {
		return Relayed{}, model.Refuse(http.StatusNotFound, "source_not_found",
			"No current assistant session has that terminal or conversation id.")
	}
	target, ok := rt.SessionByTerminal(ctx, m.To)
	if !ok || !target.IsAssistant() {
		return Relayed{}, model.Refuse(http.StatusNotFound, "target_not_found",
			"No current assistant session has that terminal id.")
	}
	// A target showing a menu would read the message as an answer to it. This
	// is the one refusal on this route that is about the far side's screen.
	if rt.Choosing(ctx, target.ID) {
		return Relayed{}, model.Refuse(http.StatusConflict, "target_busy",
			"The target is showing a menu; typing would answer it instead of delivering the message.")
	}

	label := ""
	if source.ID != "" {
		label = rt.SourceLabel(source)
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
	answer, ok, err := rt.TypeMessage(ctx, receipt, MessageSource{ID: sourceID, Assistant: string(source.Assistant), Label: label},
		MessageEffect{Source: from, Target: target.ID}, m.Text, nil)
	recorded = ok
	return answer, err
}

// typeMessage records one envelope's intent under its receipt and runs the
// typing effect. recorded reports whether the intent became durable: before
// that, the caller still holds the reservation and gives it back.
func (rt MessageRuntime) TypeMessage(ctx context.Context, receipt requestreceipt.Key, source MessageSource, message MessageEffect, body string, recordOverride func(MessageEffect, ledger.Event) ([]int64, error)) (Relayed, bool, error) {
	encoded, err := json.Marshal(SessionMessage{
		Protocol: "clawdline.message",
		Version:  1,
		Kind:     "session_message",
		Source:   source,
		Body:     body,
	})
	if err != nil || strings.ContainsAny(string(encoded), "\n\r") {
		return Relayed{}, false, model.Refuse(http.StatusInternalServerError, "encoding_failed",
			"The session message could not be encoded safely.")
	}
	if !rt.CanType() {
		return Relayed{}, false, model.Refuse(http.StatusBadGateway, "delivery_failed",
			"this daemon cannot type into a terminal")
	}
	acceptedAt := rt.Now()
	message.Accepted = acceptedAt.Unix()
	message.Wire = "<clawdline-message>" + string(encoded) + "</clawdline-message>"
	accepted, _ := json.Marshal(map[string]any{"from": message.Source, "key": receipt.Key, "stage": string(StageAccepted)})
	event := ledger.Event{Kind: "session.message.accepted", Subject: message.Target, Payload: accepted}
	var ids []int64
	if recordOverride != nil {
		ids, err = recordOverride(message, event)
	} else {
		payload, _ := json.Marshal(message)
		ids, err = rt.Store.Outbox.RecordIntent(ctx, []ledger.Event{event},
			[]ledger.Effect{{Kind: EffectMessage, Subject: message.Target, Payload: payload, Receipt: &receipt}})
		if err != nil {
			err = model.StoreError(err)
		}
	}
	if err != nil {
		return Relayed{}, false, err
	}
	results := rt.RunRecorded(ctx, ids)
	if len(results) != 1 || results[0].Answer == nil {
		return Relayed{}, true, unsettled(acceptedAt, results)
	}
	answer, err := RelayedOf(*results[0].Answer, false)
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
func unsettled(acceptedAt time.Time, results []Result) error {
	var cause error
	if len(results) == 1 {
		cause = results[0].Err
	}
	if errors.Is(cause, ErrEffectInsideWrite) {
		// A bug in this daemon, not a thing to retry into.
		return model.Refuse(http.StatusInternalServerError, "effect_inside_write",
			"The message was accepted and this daemon tried to type it while holding the store's write right; "+
				"it was refused. The message is still owed and will be typed by the next pass.")
	}
	extra := map[string]any{"retry_after": 1, "stage": string(StageAccepted), "accepted_at": acceptedAt.Unix()}
	if cause != nil && !errors.Is(cause, ledger.ErrEffectTaken) {
		extra["cause"] = cause.Error()
	}
	return model.RefuseWith(http.StatusConflict, "request_in_progress",
		"The message was accepted and is durable; whether it has reached the target's composer is not settled "+
			"here. Ask again under the same Idempotency-Key for its answer.", extra)
}

// claimed answers a request whose receipt says it is not new, and done is
// false only for a new one.
func Claimed(ctx context.Context, store ReceiptStore, receipt requestreceipt.Key, claim requestreceipt.Claim) (Relayed, error, bool) {
	switch claim.Outcome {
	case requestreceipt.New:
		return Relayed{}, nil, false
	case requestreceipt.Replay:
		r, err := RelayedOf(claim.Answer, true)
		return r, err, true
	case requestreceipt.Mismatch:
		return Relayed{}, model.Refuse(http.StatusConflict, "idempotency_key_reused",
			"This Idempotency-Key was already used for a different request; nothing was done. Use a new key."), true
	case requestreceipt.Pending:
		return Relayed{}, model.RefuseWith(http.StatusConflict, "request_in_progress",
			"The same request is being carried out now; ask again for its answer.",
			map[string]any{"retry_after": RetrySeconds(claim.RetryAfter)}), true
	case requestreceipt.Expired:
		return Relayed{}, model.Refuse(http.StatusConflict, "receipt_expired",
			"This Idempotency-Key's window has passed. The request was answered once and is not carried out "+
				"again; send it under a new key if it is still wanted."), true
	case requestreceipt.Full:
		return Relayed{}, model.RefuseWith(http.StatusTooManyRequests, "receipts_full",
			"This route holds as many answered requests as it keeps inside their window; nothing was done.",
			map[string]any{"retry_after": RetrySeconds(claim.RetryAfter)}), true
	case requestreceipt.Orphaned:
		unknown := RefusalAnswer(model.Refuse(http.StatusConflict, "request_outcome_unknown",
			"The daemon stopped while this request was being carried out, so whether it took effect is "+
				"unknown. It was not repeated; look before asking again under a new key."))
		if err := store.CompleteReceipt(ctx, receipt, *unknown); err != nil {
			return Relayed{}, model.StoreError(err), true
		}
		r, err := RelayedOf(*unknown, false)
		return r, err, true
	}
	return Relayed{}, model.Refuse(http.StatusInternalServerError, "receipt_unreadable", "The request's receipt said nothing this broker knows."), true
}

// relayedOf is a receipt's answer said again.
func RelayedOf(a requestreceipt.Answer, replayed bool) (Relayed, error) {
	if a.Status == http.StatusOK {
		var m MessageAnswer
		if err := json.Unmarshal(a.Body, &m); err != nil {
			return Relayed{}, model.RefuseRaw(http.StatusInternalServerError, "receipt_unreadable", err.Error())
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
	var r StoredRefusal
	if err := json.Unmarshal(a.Body, &r); err != nil {
		return Relayed{}, model.RefuseRaw(http.StatusInternalServerError, "receipt_unreadable", err.Error())
	}
	return Relayed{}, model.Refusal{Status: a.Status, Code: r.Code, Message: r.Message, RawMessage: true, Extra: r.Extra}
}

func RetrySeconds(d time.Duration) int {
	s := int((d + time.Second - 1) / time.Second)
	if s < 1 {
		return 1
	}
	return s
}

type MessageEffect struct {
	Target string `json:"target"`
	Source string `json:"source"`
	Wire   string `json:"wire"`
	// Accepted is when the intent became durable, carried through the effect
	// so the answer can report it beside the moment of delivery rather than
	// giving one timestamp two meanings.
	Accepted                  int64  `json:"accepted,omitempty"`
	WorkRoot                  string `json:"work_root,omitempty"`
	WorkConversation          string `json:"work_conversation,omitempty"`
	WorkTask                  string `json:"work_task,omitempty"`
	WorkRound                 int    `json:"work_round,omitempty"`
	WorkContinuation          bool   `json:"work_continuation,omitempty"`
	WorkFinished              bool   `json:"work_finished,omitempty"`
	ExpectedWorkInputRevision *int64 `json:"expected_work_input_revision,omitempty"`
}

// messageAnswer is a relayed message's answer as its receipt keeps it: when it
// was accepted, when it was delivered, and which of those the answer is.
type MessageAnswer struct {
	At       int64  `json:"at"`
	Accepted int64  `json:"accepted,omitempty"`
	Stage    string `json:"stage,omitempty"`
}

// runMessage types one message. It is not idempotent — nothing can tell
// afterwards whether the bytes went in — so a recovery never repeats an
// attempt that had begun.
func RunMessage(ctx context.Context, delivery MessageDelivery, botPrefix string, e ledger.Effect) Result {
	var m MessageEffect
	if err := json.Unmarshal(e.Payload, &m); err != nil {
		return Result{State: ledger.EffectFailed, Outcome: "unreadable effect: " + err.Error(),
			Answer: RefusalAnswer(model.Refuse(http.StatusInternalServerError, "encoding_failed", "The message could not be read back."))}
	}
	target, ok := delivery.SessionByTerminal(ctx, m.Target)
	if !ok || !target.IsAssistant() {
		return Result{State: ledger.EffectFailed, Outcome: "target gone", Release: true, Unsent: true,
			Answer: RefusalAnswer(model.Refuse(http.StatusNotFound, "target_not_found",
				"No current assistant session has that terminal id."))}
	}
	checkWork := func(ctx context.Context, live session.Session) *model.Refusal {
		if m.WorkRoot != "" {
			return delivery.CheckRootWork(ctx, m, live)
		}
		if m.WorkTask != "" {
			return delivery.CheckChildWork(ctx, m, e.Receipt, live)
		}
		return nil
	}
	if ref := checkWork(ctx, target); ref != nil {
		return Result{State: ledger.EffectFailed, Outcome: ref.Code, Unsent: true, Answer: RefusalAnswer(*ref)}
	}
	// A target showing a menu would read the message as an answer to it.
	// Nothing was typed, so the reservation is given back: a resend of the
	// same request, once the menu is gone, is still the first delivery.
	if delivery.Choosing(ctx, target.ID) {
		return Result{State: ledger.EffectFailed, Outcome: "target_busy", Release: true, Unsent: true,
			Answer: RefusalAnswer(model.Refuse(http.StatusConflict, "target_busy",
				"The target is showing a menu; typing would answer it instead of delivering the message."))}
	}
	var err error
	boundWork := m.WorkTask != "" || m.WorkRoot != ""
	botMessage := boundWork || strings.HasPrefix(m.Source, botPrefix)
	inputRecorded := false
	before := func(ctx context.Context, live session.Session) error {
		if ref := checkWork(ctx, live); ref != nil {
			return *ref
		}
		if inputRecorded {
			return nil
		}
		if err := delivery.NoteWorkInput(ctx, m); err != nil {
			return err
		}
		inputRecorded = true
		return nil
	}
	if boundWork && delivery.CanTypeBoundWork() {
		err = delivery.TypeBoundWork(ctx, target, m.Wire, before)
	} else {
		if boundWork {
			err = before(ctx, target)
		}
		if err == nil {
			err = delivery.TypeLine(ctx, target.ID, m.Wire)
		}
	}
	if err != nil {
		var busy lane.Busy
		var busyNative interface{ BusyBeforeWrite() bool }
		if errors.As(err, &busy) || (botMessage && errors.As(err, &busyNative) && busyNative.BusyBeforeWrite()) {
			return Result{State: ledger.EffectFailed, Outcome: "terminal_busy", Release: true, Unsent: true,
				Answer: RefusalAnswer(model.RefuseWith(http.StatusTooManyRequests, "terminal_busy",
					"The target's terminal was being written to and did not come free; nothing was typed.",
					map[string]any{"retry_after": 5}))}
		}
		if botMessage {
			var ref model.Refusal
			if errors.As(err, &ref) {
				return Result{State: ledger.EffectFailed, Outcome: ref.Error(), Unsent: true, Answer: RefusalAnswer(ref)}
			}
			var unsent terminal.Unsent
			if errors.As(err, &unsent) {
				return Result{State: ledger.EffectFailed, Outcome: "work_message_unsent", Release: true, Unsent: true,
					Answer: RefusalAnswer(model.Refuse(http.StatusConflict, "work_message_unsent", "The correction was refused before sending. / 修正指示尚未送出。"))}
			}
			var held terminal.Unsubmitted
			if errors.As(err, &held) {
				return Result{State: ledger.EffectFailed, Outcome: "work_message_unsubmitted",
					Answer: RefusalAnswer(model.Refuse(http.StatusConflict, "work_message_unsubmitted", "The terminal write was not submitted. Inspect the work Session before sending again."))}
			}
			return Result{State: ledger.EffectUnknown, Outcome: "work_message_delivery_unconfirmed", Stage: StageUnknown,
				Answer: RefusalAnswer(model.Refuse(http.StatusBadGateway, "work_message_delivery_unconfirmed", "The terminal write could not be confirmed. Inspect the work Session before sending again."))}
		}
		return Result{State: ledger.EffectFailed, Outcome: err.Error(),
			Answer: RefusalAnswer(model.RefuseRaw(http.StatusBadGateway, "delivery_failed", err.Error()))}
	}
	at := delivery.Now()
	// Delivered: the composer took the line. Not observed, and not
	// acknowledged — the receiver's own next turn is the evidence for those,
	// and nothing here waits for it.
	body, _ := json.Marshal(MessageAnswer{At: at.Unix(), Accepted: m.Accepted, Stage: string(StageDelivered)})
	payload, _ := json.Marshal(map[string]any{"from": m.Source, "effect": e.ID, "stage": string(StageDelivered),
		"accepted": m.Accepted, "delivered": at.Unix()})
	return Result{
		State: ledger.EffectDone, Outcome: "typed", Stage: StageDelivered,
		Answer: &receipt.Answer{Status: http.StatusOK, Body: body},
		Events: []ledger.Event{{Kind: "session.message", Subject: target.ID, Payload: payload}},
	}
}
