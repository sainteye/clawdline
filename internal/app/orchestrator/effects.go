package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"

	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/terminal"
)

// Effects: what the broker does to the world, and the rule that it is never
// done while holding the write right (D08).
//
// Every effect below is recorded as an outbox row in the transaction that
// owes it and run after that transaction commits — by the request that
// recorded it, at once, or, when that process died first, by the next broker
// on the same store (RecoverEffects). The row says whether it was ever
// attempted, and that is what lets a recovery run it exactly once: an effect
// never begun is run; one begun and unfinished is run again only when it can
// find out for itself whether it already happened, and is otherwise recorded
// as unknown rather than done twice.
//
// **An effect outlives the request that asked for it.** It used to run on the
// caller's context, and a caller is a browser tab somebody closes. The line
// was typed into the far session — that part of it reaches the world through
// a terminal, not through the HTTP connection — and then the cancelled context
// failed the store write that would have recorded it, so the bytes were in
// somebody's composer and the account of them said `pending`. A resend under
// the same Idempotency-Key found an outbox row that was open and a receipt
// that was held, and was told `request_in_progress`; and because the row's
// owner was this very process, still running, no recovery would ever take it.
// `request_in_progress` was the last thing that key ever answered.
//
// The five words the fix keeps apart, because the old shape had them as one:
//
//   - **accepted** — the intent is durable. The request may go home now; this
//     is what its answer is about, and it is true whether or not anybody is
//     still listening.
//   - **executed** — the effect ran here. Bounded by effectLifetime and by
//     nothing the caller does.
//   - **delivered** — the far side took it: the composer accepted the line.
//   - **observed** and **acknowledged** — the receiver read it, and acted. No
//     route here can claim either; the evidence is the receiver's own next
//     turn, and this daemon does not watch for it. They are named so that
//     nothing below quietly reports `delivered` as though it were one of them.

// The effect kinds.
const (
	// EffectWorktree makes a task's isolated checkout. Before W2 it was made
	// before the task existed, so a crash between the two left a checkout no
	// record named (G14).
	EffectWorktree = "worktree.add"
	// EffectCloseChild closes the tab a child was given: a spawn_failed
	// child's at once (D11), a finished child's when its linger is over
	// (linger.go). It was run after the verdict with nothing recording that
	// it was owed, so a crash in between left the tab open for good.
	EffectCloseChild = "child.close"
	// EffectPlanReviewDocument records a successful child review on its Board
	// item. The intent is committed with the task settlement, then retried
	// after a crash; the document write is idempotent by task reference.
	EffectPlanReviewDocument = "plan_review.document"
	// EffectMessage types one session's message into another's composer,
	// and answers the request that asked for it (D03).
	EffectMessage = outboxsvc.EffectMessage
	// EffectDeadLetterPush tells the person that a completion notice went
	// unacknowledged through its whole ladder (D24). The Swift app told
	// nobody: a dead letter there was a closeability reason on a row, found
	// only by somebody who already suspected it.
	EffectDeadLetterPush = outboxsvc.EffectDeadLetterPush
	// EffectWaitDelivery types a file wait's request into its owner, or its
	// release into a waiter (waits.go).
	EffectWaitDelivery = "wait.delivery"
	// EffectPauseDelivery asks a Session to park or wake at a safe turn boundary.
	EffectPauseDelivery = "session.pause.delivery"
)

var ErrEffectInsideWrite = outboxsvc.ErrEffectInsideWrite

type Stage = outboxsvc.Stage

const (
	StageAccepted     = outboxsvc.StageAccepted
	StageExecuted     = outboxsvc.StageExecuted
	StageDelivered    = outboxsvc.StageDelivered
	StageObserved     = outboxsvc.StageObserved
	StageAcknowledged = outboxsvc.StageAcknowledged
	StageUnknown      = outboxsvc.StageUnknown
)

var (
	outside       = outboxsvc.Outside
	effectContext = outboxsvc.EffectContext
	recordContext = outboxsvc.RecordContext
	refusalAnswer = outboxsvc.RefusalAnswer
)

const (
	effectLifetime    = outboxsvc.EffectLifetime
	unattendedPending = outboxsvc.UnattendedPending
	unattendedStarted = outboxsvc.UnattendedStarted
	// deferredEffectRetryLimit is how long an idempotent effect that explicitly
	// returned deferErr waits before the beat retries it, instead of stalling
	// for the full unattendedStarted crash-recovery window.
	deferredEffectRetryLimit = 10 * time.Second
)

// typeLine is TerminalIO.Type behind the effect guard.
func (b *Broker) typeLine(ctx context.Context, terminalID, text string) error {
	if err := outside(); err != nil {
		return err
	}
	if !b.canType() {
		return errors.New("this daemon cannot type into a terminal")
	}
	return b.TerminalIO.Type(ctx, terminalID, text)
}

type effectResult = outboxsvc.Result
type storedRefusal = outboxsvc.StoredRefusal

// effectHandler runs one kind of effect. idempotent says a second attempt
// finds out whether the first happened, and so may be made after a crash.
type effectHandler struct {
	idempotent bool
	run        func(ctx context.Context, b *Broker, e ledger.Effect) effectResult
}

var effectHandlers = map[string]effectHandler{
	EffectWorktree:           {idempotent: true, run: runWorktree},
	EffectCloseChild:         {idempotent: true, run: runCloseChild},
	EffectPlanReviewDocument: {idempotent: true, run: runPlanReviewDocument},
	// Codex answers a second archive by finding the first.
	EffectArchiveConversation: {idempotent: true, run: runArchiveConversation},
	EffectMessage:             {idempotent: false, run: runMessage},
	// A push cannot be asked afterwards whether it arrived, so a recovery
	// never sends one a second time.
	EffectDeadLetterPush:        {idempotent: false, run: runDeadLetterPush},
	EffectWaitDelivery:          {idempotent: false, run: runWaitDelivery},
	EffectPauseDelivery:         {idempotent: false, run: runPauseDelivery},
	EffectCapacityPush:          {idempotent: false, run: runCapacityPush},
	EffectWaitingPush:           {idempotent: false, run: runWaitingPush},
	EffectBotCompletedPush:      {idempotent: false, run: runBotCompletedPush},
	EffectBotDecisionPush:       {idempotent: false, run: runBotDecisionPush},
	EffectBotDecisionRetract:    {idempotent: false, run: runBotDecisionRetract},
	EffectWorkItemCompletedPush: {idempotent: false, run: runWorkItemCompletedPush},
	EffectSessionDeliveryPush:   {idempotent: false, run: runCompletionPush},
	EffectFanoutCompletedPush:   {idempotent: false, run: runCompletionPush},
	EffectHumanInterventionPush: {idempotent: false, run: runHumanInterventionPush},
}

func (b *Broker) reportFilesRoot() string {
	return filepath.Join(b.Dir, "report-files")
}

func (b *Broker) effectHooks() outboxsvc.EffectHooks {
	return outboxsvc.EffectHooks{
		Handler: func(kind string) (outboxsvc.Handler, bool) {
			h, ok := effectHandlers[kind]
			if !ok {
				return outboxsvc.Handler{}, false
			}
			return outboxsvc.Handler{Idempotent: h.idempotent, Run: func(ctx context.Context, e ledger.Effect) effectResult {
				return h.run(ctx, b, e)
			}}, true
		},
		Finish: func(ctx context.Context, e ledger.Effect, res effectResult, answer *receipt.Answer) (bool, error) {
			var message messageEffect
			if e.Kind == EffectMessage && json.Unmarshal(e.Payload, &message) == nil && message.WorkContinuation {
				return true, b.finishAssistantContinuation(ctx, e, message, res, answer)
			}
			return false, nil
		},
		RunTimeout: func(kind string) time.Duration {
			if kind == EffectCallbackStart && b.Resources.Managed != nil {
				return reclaimDeadline
			}
			return 0
		},
		Now:        b.now,
		RetryDelay: deferredEffectRetryLimit,
	}
}

func (b *Broker) runEffect(ctx context.Context, id int64) (effectResult, error) {
	return b.Outbox.Run(ctx, b.Store, b.effectHooks(), id)
}

func (b *Broker) finishEffect(ctx context.Context, e ledger.Effect, res effectResult) error {
	return b.Outbox.Finish(ctx, b.Store, b.effectHooks(), e, res)
}

func (b *Broker) runRecorded(ctx context.Context, ids []int64) []effectResult {
	return b.Outbox.RunRecorded(ctx, b.Store, b.effectHooks(), ids)
}

func (b *Broker) settleEffect(ctx context.Context, e ledger.Effect, why string) int {
	return b.Outbox.Settle(ctx, b.Store, b.effectHooks(), e, why)
}

func (b *Broker) collectRecoverableEffects(ctx context.Context) (adopted, unattended []ledger.Effect) {
	return b.Outbox.CollectRecoverable(ctx, b.Store, b.now)
}

// RecoverEffects settles the effects nobody is attending to, and settles each
// one exactly once: an effect never attempted is run now; one attempted and
// unfinished is run again only when its handler can tell whether the first
// attempt happened, and is otherwise recorded `unknown` — with the request it
// answered told so — rather than done twice. It answers how many it settled.
//
// Two sets, for two different ways of being unattended.
//
//   - A broker that has since died left rows under its own name. They are
//     taken over by AdoptEffects, which proves the owner gone before it moves
//     one.
//   - This broker's own rows, recorded by a request that then went away —
//     `unattended` below. AdoptEffects will not touch these and must not: an
//     owner that is running is exactly what it refuses to take from. Only this
//     process knows which of its rows have somebody on them, so only this
//     process can settle the rest, and the proof it uses is the in-memory hold
//     plus an age past which a row that is still unheld is not a race.
func (b *Broker) RecoverEffects(ctx context.Context) int {
	return b.recoverEffects(ctx, nil)
}

func (b *Broker) recoverEffects(ctx context.Context, rd *reading) int {
	adopted, unattended := b.collectRecoverableEffects(ctx)
	n := b.drainRecoveredEffects(ctx, rd, adopted, unattended, true)
	n += b.drainRecoveredEffects(ctx, rd, adopted, unattended, false)
	return n
}

func (b *Broker) drainRecoveredEffects(ctx context.Context, rd *reading, adopted, unattended []ledger.Effect, workResultsOnly bool) int {
	// Delivery receipts deliberately leave their push pending. Share the beat's
	// single machine reading; standalone recovery reads lazily only if needed.
	settle := func(e ledger.Effect, why string) int {
		if e.Kind == EffectSessionDeliveryPush && e.State == ledger.EffectPending {
			if rd == nil {
				r := b.read(ctx)
				rd = &r
			}
			return b.settleDeliveryPush(ctx, e, *rd)
		}
		if b.holdBotDecisionPush(e) {
			return 0 // Left pending; the next beat looks again.
		}
		return b.settleEffect(ctx, e, why)
	}
	n := 0
	// Prioritize finished work-result effects across BOTH adopted (post-restart)
	// and unattended effects before slower proactive reminders.
	for _, e := range adopted {
		if isWorkResultEffect(e.Kind) == workResultsOnly {
			n += settle(e, "The broker that began this effect stopped before it recorded the outcome, "+
				"and this kind cannot find out whether it happened; it is not repeated.")
		}
	}
	for _, e := range unattended {
		if isWorkResultEffect(e.Kind) == workResultsOnly {
			n += settle(e, "The request that recorded this effect went away while it was being carried "+
				"out, and this kind cannot find out whether it happened; it is not repeated.")
		}
	}
	return n
}

func isWorkResultEffect(kind string) bool {
	return kind == EffectAssistantWorkCompleted || kind == EffectAssistantRootDelivered
}

type worktreeEffect struct {
	Repository string `json:"repository"`
	Path       string `json:"path"`
	Branch     string `json:"branch"`
	Base       string `json:"base"`
	Detached   bool   `json:"detached,omitempty"`
}

func runPlanReviewDocument(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	if b.Outbox.RecordPlanReview == nil {
		return effectResult{State: ledger.EffectFailed, Outcome: "plan review document handler unavailable"}
	}
	if err := b.Outbox.RecordPlanReview(ctx, e.Subject); err != nil {
		log.Printf("orchestrator: task %s: plan review document could not be recorded: %v", e.Subject, err)
		return effectResult{State: ledger.EffectFailed, Outcome: err.Error(), Err: err}
	}
	return effectResult{State: ledger.EffectDone, Outcome: "plan review document recorded"}
}

// runWorktree makes the checkout, or finds it already made — the branch at
// that path is the answer to "did the first attempt happen".
func runWorktree(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	var w worktreeEffect
	if err := json.Unmarshal(e.Payload, &w); err != nil {
		return effectResult{State: ledger.EffectFailed, Outcome: "unreadable effect: " + err.Error()}
	}
	payload := func(extra map[string]any) json.RawMessage {
		body := map[string]any{"task": e.Subject, "path": w.Path, "branch": w.Branch}
		for k, v := range extra {
			body[k] = v
		}
		out, _ := json.Marshal(body)
		return out
	}
	if dirExists(w.Path) {
		if w.Detached {
			if entries, err := b.Resources.Git.Worktrees(ctx, w.Repository); err == nil {
				for _, entry := range entries {
					if filepath.Clean(entry.Path) == filepath.Clean(w.Path) && entry.Detached && entry.Head == w.Base {
						return effectResult{State: ledger.EffectDone, Outcome: "already there",
							Events: []ledger.Event{{Kind: "task.worktree.added", Subject: e.Subject, Payload: payload(map[string]any{"already": true})}}}
					}
				}
			}
			return effectResult{State: ledger.EffectFailed, Outcome: "the detached checkout path is taken by something else",
				Events: []ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(nil)}}}
		}
		if exists, known := b.Resources.Git.BranchExists(ctx, w.Repository, w.Branch); known && exists {
			return effectResult{State: ledger.EffectDone, Outcome: "already there",
				Events: []ledger.Event{{Kind: "task.worktree.added", Subject: e.Subject, Payload: payload(map[string]any{"already": true})}}}
		}
		return effectResult{State: ledger.EffectFailed, Outcome: "the checkout path is taken by something else",
			Events: []ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(nil)}}}
	}
	if w.Detached {
		if err := b.Resources.Git.AddDetachedWorktree(ctx, w.Repository, w.Path, w.Base); err != nil {
			return effectResult{State: ledger.EffectFailed, Outcome: err.Error(),
				Events: []ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(map[string]any{"error": err.Error()})}}}
		}
		return effectResult{State: ledger.EffectDone, Outcome: "added",
			Events: []ledger.Event{{Kind: "task.worktree.added", Subject: e.Subject, Payload: payload(nil)}}}
	}
	if err := b.Resources.Git.AddWorktree(ctx, w.Repository, w.Path, w.Branch, w.Base); err != nil {
		return effectResult{State: ledger.EffectFailed, Outcome: err.Error(),
			Events: []ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(map[string]any{"error": err.Error()})}}}
	}
	return effectResult{State: ledger.EffectDone, Outcome: "added",
		Events: []ledger.Event{{Kind: "task.worktree.added", Subject: e.Subject, Payload: payload(nil)}}}
}

// --- child.close ----------------------------------------------------------

type closeChildEffect struct {
	// Backend is empty for tmux — every effect written before iTerm2 tabs
	// were closed is one — and "iterm" for an iTerm2 session, whose id is
	// then Pane.
	Backend  string `json:"backend,omitempty"`
	Pane     string `json:"pane"`
	Session  string `json:"session"`
	NativeID string `json:"native_id,omitempty"`
	CWD      string `json:"cwd,omitempty"`
	// Before is when the task ended, in Unix seconds, for an iTerm2 child:
	// a job still running in its tab is ended as the child's only when it
	// began before then (terminal.Launcher.CloseITermChild). Zero ends none.
	Before           int64  `json:"before,omitempty"`
	WorkConversation string `json:"work_conversation,omitempty"`
}

// runCloseChild closes the pane this broker made only while it is still one of
// the panes of the session named for the task, or the iTerm2 session by the id
// iTerm2 gave back (see closeChild). A second attempt after a crash finds the
// pane or session gone and closes nothing.
func runCloseChild(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	var c closeChildEffect
	if err := json.Unmarshal(e.Payload, &c); err != nil {
		return effectResult{State: ledger.EffectFailed, Outcome: "unreadable effect: " + err.Error()}
	}
	if c.WorkConversation != "" {
		r, _, err := b.Record(ctx, e.Subject)
		if err != nil {
			return effectResult{DeferErr: err}
		}
		if r.botWorker() && r.AssistantReview != nil && (r.AssistantReview.EndReason == assistantReviewClosed ||
			r.AssistantReview.EndReason == assistantReviewTimeout) {
			return effectResult{State: ledger.EffectDone, Outcome: "work_close_requires_audit"}
		}
	}
	if c.Backend == "owned" {
		return b.runCloseOwnedChild(ctx, e, c)
	}
	if c.WorkConversation != "" {
		target, ok := b.sessionByTerminal(ctx, c.Pane)
		if ok && target.ConversationID != "" && target.ConversationID != c.WorkConversation {
			return effectResult{State: ledger.EffectDone, Outcome: "work_session_replaced"}
		}
		if c.Backend == "iterm" && (!ok || target.ConversationID == "") {
			return effectResult{State: ledger.EffectFailed, Outcome: "work_session_unconfirmed"}
		}
	}
	if b.Launcher == nil {
		return effectResult{State: ledger.EffectFailed, Outcome: "this daemon has no launcher"}
	}
	var (
		closed bool
		err    error
	)
	switch c.Backend {
	case "":
		closed, err = b.Launcher.CloseTmuxSession(ctx, c.Pane, c.Session)
	case "iterm":
		closer, ok := b.Launcher.(itermCloser)
		if !ok {
			return effectResult{State: ledger.EffectFailed, Outcome: "this daemon cannot close an iTerm2 session"}
		}
		var before time.Time
		if c.Before > 0 {
			before = time.Unix(c.Before, 0)
		}
		closed, err = closer.CloseITermChild(ctx, c.Pane, before)
	default:
		return effectResult{State: ledger.EffectFailed, Outcome: "no close for a " + c.Backend + " child"}
	}
	body := map[string]any{"task": e.Subject, "pane": c.Pane, "session": c.Session, "closed": closed}
	if c.Backend != "" {
		body["backend"] = c.Backend
	}
	res := effectResult{State: ledger.EffectDone, Outcome: "closed"}
	if !closed {
		res.Outcome = "not closed"
	}
	if err != nil {
		body["error"] = err.Error()
		res.State, res.Outcome = ledger.EffectFailed, err.Error()
		// A close the terminal did not answer, and a look afterwards could
		// not settle: neither done nor failed, and not tried again.
		var unconfirmed terminal.Unconfirmed
		if errors.As(err, &unconfirmed) {
			body["unconfirmed"] = true
			res.State = ledger.EffectUnknown
		}
	}
	payload, _ := json.Marshal(body)
	res.Events = []ledger.Event{{Kind: "task.child.closed", Subject: e.Subject, Payload: payload}}
	return res
}

// --- session.message ------------------------------------------------------

type messageEffect = outboxsvc.MessageEffect

func runMessage(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return outboxsvc.RunMessage(ctx, messageDelivery{b}, AssistantWorkMessageSourcePrefix, e)
}

// --- notice.dead_letter.push ----------------------------------------------

type deadLetterEffect = outboxsvc.DeadLetterEffect

var (
	deadLetterText     = outboxsvc.DeadLetterText
	heldReasonLanguage = outboxsvc.HeldReasonLanguage
	heldReason         = outboxsvc.HeldReason
)

func runDeadLetterPush(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return b.Outbox.RunDeadLetterPush(ctx, func(ctx context.Context, id string) (outboxsvc.DeadLetterTask, error) {
		r, _, err := b.Record(ctx, id)
		return outboxsvc.DeadLetterTask{ID: r.ID, Title: r.Title, State: string(r.State), RootTerminalID: r.RootTerminalID}, err
	}, e)
}

func (b *Broker) fault(point string, e ledger.Effect) { b.Outbox.Fault(point, e) }
