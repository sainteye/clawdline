package outboxsvc

import (
	"context"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/productcopy"
)

type NoticeHold struct {
	Code    string
	Message string
}

type NoticeCoordinator interface {
	UpdateBrokerNoticeWith(context.Context, ledger.NoticeExpect, ledger.BrokerNotice, []ledger.Event, []ledger.Effect) (bool, []int64, error)
	CompletionNotices(context.Context, time.Time, bool, int) ([]ledger.BrokerNotice, error)
}

type DueNoticeReader interface {
	DueBrokerNotices(context.Context, time.Time, int) ([]ledger.BrokerNotice, error)
}

type NoticeLedger struct {
	Coord   NoticeCoordinator
	Notices DueNoticeReader
}

// NoticeSubject is the data a delivery needs from a task, alongside the
// original record used to render the message or settle its landing.
type NoticeSubject[R any] struct {
	Record R
	ID     string
	Root   *model.RootRef
	Notice *model.Notice
}

// NoticeDelivery supplies the task and terminal operations a notice can perform.
type NoticeDelivery[R any] interface {
	Load(context.Context, string) (NoticeSubject[R], error)
	TerminalFor(context.Context, string, string) (session.Session, error)
	Choosing(context.Context, string) bool
	NoticeRead(context.Context, session.Session, string) (bool, error)
	Composer(context.Context, string, string) (ComposerState, string)
	MayStash(string) bool
	StashDraft(string, *string) Prepare
	SettleEmpty(context.Context, R) bool
	Wire(context.Context, R) (string, error)
	CanType() bool
	Type(context.Context, string, string, Prepare) error
	NothingTyped(error) bool
	StashWithheld(error) bool
	Live(context.Context) []session.Session
}

type NoticePolicy struct {
	Attempts                                  int
	HoldStep, MaxHold, MaxChoosing, RetypeAge time.Duration
	PageSize                                  int
	AckWait                                   func(int) time.Duration
}

// NoticePump owns the notice state transitions and retry policy. It connects
// a ledger to the delivery operations for the current broker invocation.
type NoticePump[R any] struct {
	Memory      *Service[R]
	Store       NoticeLedger
	Delivery    NoticeDelivery[R]
	Policy      NoticePolicy
	Now         func() time.Time
	Language    func() string
	RawLanguage string
	RunRecorded func(context.Context, []int64) []Result
}

var zeroTime time.Time

// PumpNotices makes one pass over the notices that are due.
//
// At most eight per pass, oldest deadline first, so a machine that was asleep
// for an hour does not type sixty lines into one composer the moment it wakes.
func (p NoticePump[R]) Pump(ctx context.Context) int {
	now := p.Now()
	due, err := p.Store.Notices.DueBrokerNotices(ctx, now, 32)
	if err != nil {
		return 0
	}
	sent := 0
	tried := 0
	for _, n := range due {
		if tried >= 8 {
			break
		}
		// A root that was showing a menu is asked again after its deferral,
		// which lives in memory: "it was still choosing ten seconds ago" is
		// an observation, and writing it down every pass is the Swift app's
		// six-megabyte clock over again.
		if p.Memory.noticeMemory.deferredUntil(n.ID, now).After(now) {
			continue
		}
		r, err := p.Delivery.Load(ctx, n.TaskID)
		if err != nil || r.Notice == nil || r.Notice.ID != n.ID || !r.Notice.ObservedAt.IsZero() {
			continue
		}
		tried++
		if p.attemptNotice(ctx, r) {
			sent++
		}
	}
	p.retypeDeadLetters(ctx, now)
	return sent
}

// attemptNotice delivers one notice, or records why it did not.
//
// The typing happens outside any lock, because it takes seconds and holds a
// terminal. What it learned is then recorded only if the notice is still in
// the state and at the attempt count it was read at: an ACK that lands while
// this is typing wins, and the attempt is discarded rather than written back
// over it — by the ledger's compare-and-set, not by anybody remembering to
// re-read.
func (p NoticePump[R]) attemptNotice(ctx context.Context, r NoticeSubject[R]) bool {
	seen := *r.Notice
	at := p.Now()

	if seen.Attempts >= p.Policy.Attempts {
		p.Move(ctx, r.ID, seen, "task.completion.dead_letter", func(n *model.Notice) {
			DeadLetter(n, at)
		})
		return false
	}

	if r.Root == nil {
		return p.spendAttempt(ctx, r.ID, seen, at, "root_missing", "This task has no root to tell.")
	}
	target, err := p.Delivery.TerminalFor(ctx, r.Root.SessionID, r.Root.Assistant)
	if err != nil {
		if ref, ok := err.(model.Refusal); ok && ref.Code == "conversation_ambiguous" {
			return p.spendAttempt(ctx, r.ID, seen, at, "conversation_ambiguous", ref.Message)
		}
		return p.spendAttempt(ctx, r.ID, seen, at, "root_missing",
			"The root session is not on this machine right now.")
	}
	// A copy already typed may be one the root has read. If its own record
	// says so, typing it again wakes a whole conversation to read a line it
	// has (2026-10-02), and the sequence ends here instead.
	if p.noticeInConversation(ctx, r.ID, seen, target, at) {
		return false
	}
	// A root showing a chooser would have the notice typed into its menu.
	// Waiting costs a pass; typing costs an answer nobody gave.
	if p.Delivery.Choosing(ctx, target.ID) {
		return p.holdNotice(ctx, r.ID, seen, at, HoldChoosing)
	}
	native := NativeNoticeTarget(target)
	if native && (target.Menu != nil || target.State != session.StateIdle) {
		return p.holdNotice(ctx, r.ID, seen, at, NoticeHold{"native_not_idle", productcopy.Format(p.RawLanguage, "notice.native_wait", nil)})
	}
	state, draft := ComposerEmpty, ""
	if !native {
		state, draft = p.Delivery.Composer(ctx, target.ID, r.Root.Assistant)
	}
	var prepare Prepare
	composer := ""
	switch state {
	case ComposerDraft:
		// A root whose composer holds a half-written line would have the notice
		// appended to it and submitted with it. Unless it is Claude Code's own
		// suggestion, or a draft its stash can keep (stash.go) — which is only
		// asked of text that stood still for a whole hold, because a person
		// still typing is somebody whose next keystroke lands after the stash.
		text := draft
		if p.Memory.sawDraft(seen.ID, text) != text || !p.Delivery.MayStash(r.Root.Assistant) {
			return p.holdNotice(ctx, r.ID, seen, at, HoldComposer)
		}
		prepare = p.Delivery.StashDraft(text, &composer)
	case ComposerQueued:
		// Something is already waiting to be read there. Whether that matters
		// depends on whether it is this notice: a copy typed once and not yet
		// reached is exactly what the person saw four times, and a second copy
		// behind it changes nothing except how many they read. A notice never
		// delivered queues behind whatever that is, which is how it gets read.
		if !seen.DeliveredAt.IsZero() {
			return p.holdNotice(ctx, r.ID, seen, at, holdQueued)
		}
	}
	// A child with nothing to land is recorded so before the line is typed,
	// and the line says that instead of asking a root to (settleEmpty). An
	// error is the detector's to say: it asks again within the minute.
	if settled := p.Delivery.SettleEmpty(ctx, r.Record); settled {
		if now, err := p.Delivery.Load(ctx, r.ID); err == nil {
			r = now
		}
	}
	wire, err := p.Delivery.Wire(ctx, r.Record)
	if err != nil {
		return p.spendAttempt(ctx, r.ID, seen, at, "transport_failed", err.Error())
	}
	if !p.Delivery.CanType() {
		return p.spendAttempt(ctx, r.ID, seen, at, "transport_failed",
			"this daemon cannot type into a terminal")
	}
	if err := p.Delivery.Type(ctx, target.ID, wire, prepare); err != nil {
		// A hold for the same reason as a chooser: the root's terminal was
		// being written to by somebody else (its lane, D22), and nothing was
		// typed.
		var busy lane.Busy
		if errors.As(err, &busy) {
			return p.holdNotice(ctx, r.ID, seen, at, holdLane)
		}
		// The look inside the lane did not clear the composer, and nothing
		// was typed: the draft is held for as it was before stash.go.
		if p.Delivery.StashWithheld(err) {
			return p.holdNotice(ctx, r.ID, seen, at, HoldComposer)
		}
		if native && !p.Delivery.NothingTyped(err) {
			p.Move(ctx, r.ID, seen, "task.completion.dead_letter", func(n *model.Notice) {
				DeadLetter(n, at)
				n.Attempts++
				n.LastAttemptAt = at
				n.LastError = &model.NoticeError{Code: "native_delivery_uncertain", Message: productcopy.Format(p.RawLanguage, "notice.native_uncertain", nil), At: at}
			})
			return false
		}
		return p.spendAttempt(ctx, r.ID, seen, at, "transport_failed", err.Error())
	}

	var how map[string]any
	if composer != "" {
		how = map[string]any{"composer": composer}
	}
	p.MoveWith(ctx, r.ID, seen, "task.completion.delivered", how, func(n *model.Notice) {
		n.Attempts++
		n.LastAttemptAt = at
		n.State = model.NoticeDelivered
		n.Recipient = target.ID
		n.LastError = nil
		if n.DeliveredAt.IsZero() {
			n.DeliveredAt = at
		}
		// Armed again on purpose: delivered is not observed. On the other
		// ladder, though — what this one waits for is somebody finishing a
		// turn and answering, and nothing about that is helped by asking
		// again inside a minute.
		n.NextRetryAt = at.Add(p.Policy.AckWait(n.Attempts))
	})
	p.Memory.forgetDraft(seen.ID)
	return true
}

// SeenInTranscript is how a notice is marked read when the root's own record
// shows it handed to the model (noticeInConversation).
const SeenInTranscript = "transcript"

// noticeInConversation ends the resend of a delivered notice the root has
// read, and answers whether it did.
//
// **Read is not handled.** Until 2026-10-02 the only thing that stopped the
// resend was `clawdline task ack`, which the line then asked for and which a root
// read as "I have dealt with this" — so it put the ACK off until it had
// integrated the child, and every rung of the acknowledgement ladder typed the
// same notice at it again, each one a turn over its whole context. What the
// resend exists for is a root that never got the line, and the root's own
// record answers that: the notice as a submitted turn, or as the queued line a
// running turn took. That is recorded as ObservedAt, the notice stays
// `delivered` and is never typed again; the ACK is still the receipt that
// closes it — sent now by `clawdline task show` or `task wait` once it has
// printed the result — and the landing is still its own record, not implied
// by either.
//
// Only a delivered notice is asked about — one never typed cannot have been
// read — and only a definite yes counts. A record that cannot be found or read
// to the notice is "could not check", and the notice is typed again exactly as
// it was before this rung existed: a lost wakeup costs more than a repeated one.
func (p NoticePump[R]) noticeInConversation(ctx context.Context, taskID string, seen model.Notice, target session.Session, at time.Time) bool {
	if seen.State != model.NoticeDelivered || seen.DeliveredAt.IsZero() {
		return false
	}
	read, err := p.Delivery.NoticeRead(ctx, target, seen.ID)
	if err != nil || !read {
		return false
	}
	p.MoveWith(ctx, taskID, seen, "task.completion.observed",
		map[string]any{"how": SeenInTranscript}, func(n *model.Notice) {
			n.ObservedAt = at
			n.NextRetryAt = zeroTime
			n.LastError = nil
		})
	p.Memory.ForgetNotice(seen.ID)
	return true
}

// spendAttempt records one attempt that put nothing on the root's screen, and
// arms the next on the failure ladder.
func (p NoticePump[R]) spendAttempt(ctx context.Context, taskID string, seen model.Notice, at time.Time, code, message string) bool {
	p.Move(ctx, taskID, seen, "task.completion.attempt", func(n *model.Notice) {
		n.Attempts++
		n.LastAttemptAt = at
		n.LastError = &model.NoticeError{Code: code, Message: message, At: at}
		// The Swift app's rule: the attempt that uses the last of the budget
		// ends the sequence then, rather than one ladder rung later.
		if n.Attempts >= p.Policy.Attempts {
			n.State = model.NoticeDeadLetter
			n.DeadLetterAt = at
			n.NextRetryAt = zeroTime
			return
		}
		n.NextRetryAt = at.Add(model.RetryDelay(n.Attempts))
	})
	return false
}

var (
	HoldChoosing = NoticeHold{"root_choosing",
		"The root is showing something waiting to be answered; a line typed at it would answer that instead."}
	holdLane = NoticeHold{"terminal_busy",
		"Somebody else is writing to the root's terminal; nothing was typed."}
	HoldComposer = NoticeHold{"composer_occupied",
		"The root's composer already holds something; a line typed at it would be appended to that and submitted with it."}
	holdQueued = NoticeHold{"notice_queued",
		"A copy of this notice is already waiting to be read in the root's composer."}
)

// holdNotice defers one notice without spending an attempt, and writes the
// reason the first time it is held for it. It always answers false: nothing was
// sent.
func (p NoticePump[R]) holdNotice(ctx context.Context, taskID string, seen model.Notice, at time.Time, h NoticeHold) bool {
	held := seen.LastError != nil && seen.LastError.Code == h.Code
	if held && h == HoldChoosing && at.Sub(seen.LastError.At) >= p.Policy.MaxChoosing {
		since := seen.LastError.At
		p.Move(ctx, taskID, seen, "task.completion.dead_letter", func(n *model.Notice) {
			n.State = model.NoticeDeadLetter
			n.DeadLetterAt = at
			n.NextRetryAt = zeroTime
			n.LastError = &model.NoticeError{Code: h.Code, At: since,
				Message: h.Message + " Held since then without spending an attempt, up to its ceiling of " +
					p.Policy.MaxChoosing.String() + "; it is typed once more when the root next reads idle."}
		})
		return false
	}
	if held && h != HoldChoosing && at.Sub(seen.LastError.At) >= p.Policy.MaxHold {
		return p.spendAttempt(ctx, taskID, seen, at, h.Code,
			h.Message+" Held for "+p.Policy.MaxHold.String()+" for this reason, so this attempt is spent rather than held again.")
	}
	if !held {
		// Once per hold, not once per pass: a clock written down every pass is
		// the Swift app's six-megabyte file over again (observe.go). What the
		// row carries afterwards is the reason and when the hold began, which
		// is what both the limit above and a person reading the ledger need.
		p.Move(ctx, taskID, seen, "task.completion.held", func(n *model.Notice) {
			n.LastError = &model.NoticeError{Code: h.Code, Message: h.Message, At: at}
			n.NextRetryAt = at.Add(p.Policy.HoldStep)
		})
	}
	p.Memory.deferNotice(seen.ID, at.Add(p.Policy.HoldStep))
	return false
}

// retypeDeadLetters types each recent dead letter once more, the first time
// its root reads idle.
//
// A dead letter is the end of the ladder, and until now it stayed dead until
// somebody called reconcile — which nobody did, because the root it was for had
// never heard of it. An idle root is the one moment typing costs nothing: no
// menu to answer by accident, no turn to interrupt, an empty composer. So the
// notice is typed there once, the attempt is recorded (attempts past the limit
// is the durable mark that it was spent), and the notice stays a dead letter:
// no second push, still listed, still acknowledged the ordinary way. Anything
// short of idle — not live, working, a menu, a draft, a lane somebody else
// holds — waits for a later look without spending it.
func (p NoticePump[R]) retypeDeadLetters(ctx context.Context, now time.Time) {
	rows, err := p.Store.Coord.CompletionNotices(ctx, zeroTime, false, p.Policy.PageSize)
	if err != nil {
		return
	}
	var live []session.Session
	read := false
	for _, row := range rows {
		n := NoticeOf(row)
		if n.State != model.NoticeDeadLetter || n.Attempts > p.Policy.Attempts || now.Sub(n.DeadLetterAt) > p.Policy.RetypeAge ||
			!n.ObservedAt.IsZero() {
			continue
		}
		if p.Memory.noticeMemory.deferredUntil(n.ID, now).After(now) {
			continue
		}
		r, err := p.Delivery.Load(ctx, row.TaskID)
		if err != nil || r.Notice == nil || r.Notice.ID != n.ID || r.Root == nil || r.Root.SessionID == "" {
			continue
		}
		if !read {
			live = p.Delivery.Live(ctx)
			read = true
		}
		if !p.RetypeIfIdle(ctx, r, live, now) {
			p.Memory.deferNotice(n.ID, now.Add(p.Policy.HoldStep))
		}
	}
}

// retypeIfIdle types one dead letter at its root if that root reads idle now,
// answering whether it was typed.
func (p NoticePump[R]) RetypeIfIdle(ctx context.Context, r NoticeSubject[R], live []session.Session, now time.Time) bool {
	if r.Notice != nil && r.Notice.LastError != nil && r.Notice.LastError.Code == "native_delivery_uncertain" {
		return false
	}
	var target session.Session
	found := 0
	for _, s := range live {
		if s.IsAssistant() && s.ConversationID == r.Root.SessionID &&
			(r.Root.Assistant == "" || string(s.Assistant) == r.Root.Assistant) {
			target = s
			found++
		}
	}
	if found != 1 || target.State != session.StateIdle || !p.Delivery.CanType() {
		return false
	}
	if p.Delivery.Choosing(ctx, target.ID) {
		return false
	}
	if target.Menu != nil {
		return false
	}
	if !NativeNoticeTarget(target) {
		if state, _ := p.Delivery.Composer(ctx, target.ID, r.Root.Assistant); state != ComposerEmpty {
			return false
		}
	}
	wire, err := p.Delivery.Wire(ctx, r.Record)
	if err != nil {
		return false
	}
	seen := *r.Notice
	typeErr := p.Delivery.Type(ctx, target.ID, wire, nil)
	var busy lane.Busy
	if errors.As(typeErr, &busy) {
		return false
	}
	p.Move(ctx, r.ID, seen, "task.completion.retyped", func(n *model.Notice) {
		n.Attempts = max(n.Attempts, p.Policy.Attempts) + 1
		n.LastAttemptAt = now
		if typeErr != nil {
			n.LastError = &model.NoticeError{Code: "transport_failed", Message: typeErr.Error(), At: now}
			if NativeNoticeTarget(target) && !p.Delivery.NothingTyped(typeErr) {
				n.LastError = &model.NoticeError{Code: "native_delivery_uncertain", Message: productcopy.Format(p.RawLanguage, "notice.native_uncertain", nil), At: now}
			}
			return
		}
		n.Recipient = target.ID
		if n.DeliveredAt.IsZero() {
			n.DeliveredAt = now
		}
	})
	return typeErr == nil
}

// Native turns have no terminal composer. Their Host supplies delivery and read
// receipts, and a possibly written prompt is never automatically replayed.
func NativeNoticeTarget(row session.Session) bool {
	return row.Backend == session.BackendOwned && row.Binding == session.BindingProtocol && (row.Assistant == session.AssistantAntigravity || row.Assistant == session.AssistantGrok)
}
