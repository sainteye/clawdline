package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/terminal"
)

type Stage = outboxsvc.Stage

type effectHandler struct {
	idempotent bool
	run        func(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult
}

func serviceEffect(run func(*Broker, context.Context, ledger.Effect) brokerstate.EffectResult) func(context.Context, *Broker, ledger.Effect) brokerstate.EffectResult {
	return func(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
		return run(b, ctx, e)
	}
}

var effectHandlers = map[string]effectHandler{
	brokerstate.EffectWorktree:           {idempotent: true, run: runWorktree},
	brokerstate.EffectCloseChild:         {idempotent: true, run: runCloseChild},
	brokerstate.EffectPlanReviewDocument: {idempotent: true, run: runPlanReviewDocument},
	// Codex answers a second archive by finding the first.
	brokerstate.EffectArchiveConversation:     {idempotent: true, run: runArchiveConversation},
	brokerstate.EffectMessage:                 {idempotent: false, run: runMessage},
	dispatchsvc.EffectHandoffReceipt:          {idempotent: false, run: runMessage},
	dispatchsvc.EffectCallbackStart:           {idempotent: true, run: serviceEffect((*Broker).RunCallbackStart)},
	dispatchsvc.EffectCallbackStop:            {idempotent: true, run: serviceEffect((*Broker).RunCallbackStop)},
	brokerstate.EffectAssistantRootDelivered:  {idempotent: true, run: serviceEffect((*Broker).RunAssistantRootDelivered)},
	brokerstate.EffectAssistantRootClosed:     {idempotent: true, run: serviceEffect((*Broker).RunAssistantRootClosed)},
	brokerstate.EffectAssistantRootReconciled: {idempotent: true, run: serviceEffect((*Broker).RunAssistantRootReconciled)},
	// A push cannot be asked afterwards whether it arrived, so a recovery
	// never sends one a second time.
	brokerstate.EffectDeadLetterPush:        {idempotent: false, run: runDeadLetterPush},
	brokerstate.EffectWaitDelivery:          {idempotent: false, run: serviceEffect((*Broker).RunWaitDelivery)},
	brokerstate.EffectPauseDelivery:         {idempotent: false, run: serviceEffect((*Broker).RunPauseDelivery)},
	brokerstate.EffectCapacityPush:          {idempotent: false, run: runCapacityPush},
	brokerstate.EffectWaitingPush:           {idempotent: false, run: runWaitingPush},
	EffectBotCompletedPush:                  {idempotent: false, run: runBotCompletedPush},
	EffectBotDecisionPush:                   {idempotent: false, run: runBotDecisionPush},
	EffectBotDecisionRetract:                {idempotent: false, run: runBotDecisionRetract},
	brokerstate.EffectWorkItemCompletedPush: {idempotent: false, run: runWorkItemCompletedPush},
	brokerstate.EffectSessionDeliveryPush:   {idempotent: false, run: runCompletionPush},
	brokerstate.EffectFanoutCompletedPush:   {idempotent: false, run: runCompletionPush},
	brokerstate.EffectHumanInterventionPush: {idempotent: false, run: runHumanInterventionPush},
}

func (b *Broker) ReportFilesRoot() string {
	return filepath.Join(b.Dir, "report-files")
}

func (b *Broker) effectHooks() outboxsvc.EffectHooks {
	return outboxsvc.EffectHooks{
		Handler: func(kind string) (outboxsvc.Handler, bool) {
			h, ok := effectHandlers[kind]
			if !ok {
				return outboxsvc.Handler{}, false
			}
			return outboxsvc.Handler{Idempotent: h.idempotent, Run: func(ctx context.Context, e ledger.Effect) brokerstate.EffectResult {
				return h.run(ctx, b, e)
			}}, true
		},
		Finish: func(ctx context.Context, e ledger.Effect, res brokerstate.EffectResult, answer *receipt.Answer) (bool, error) {
			var message brokerstate.MessageEffect
			if e.Kind == brokerstate.EffectMessage && json.Unmarshal(e.Payload, &message) == nil && message.WorkContinuation {
				return true, b.finishAssistantContinuation(ctx, e, message, res, answer)
			}
			return false, nil
		},
		RunTimeout: func(kind string) time.Duration {
			if kind == dispatchsvc.EffectCallbackStart && b.Resources.Managed != nil {
				return beatsvc.ReclaimDeadline
			}
			return 0
		},
		Now:        b.Now,
		RetryDelay: brokerstate.DeferredEffectRetryLimit,
	}
}

func (b *Broker) runEffect(ctx context.Context, id int64) (brokerstate.EffectResult, error) {
	return b.Outbox.Run(ctx, b.Store, b.effectHooks(), id)
}

func (b *Broker) finishEffect(ctx context.Context, e ledger.Effect, res brokerstate.EffectResult) error {
	return b.Outbox.Finish(ctx, b.Store, b.effectHooks(), e, res)
}

func (b *Broker) RunRecorded(ctx context.Context, ids []int64) []brokerstate.EffectResult {
	return b.Outbox.RunRecorded(ctx, b.Store, b.effectHooks(), ids)
}

func (b *Broker) settleEffect(ctx context.Context, e ledger.Effect, why string) int {
	return b.Outbox.Settle(ctx, b.Store, b.effectHooks(), e, why)
}

func (b *Broker) CollectRecoverableEffects(ctx context.Context) (adopted, unattended []ledger.Effect) {
	return b.Outbox.CollectRecoverable(ctx, b.Store, b.Now)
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
	return b.RecoverStoredEffects(ctx, nil)
}

func (b *Broker) RecoverStoredEffects(ctx context.Context, rd *brokerstate.Reading) int {
	adopted, unattended := b.CollectRecoverableEffects(ctx)
	n := b.DrainRecoveredEffects(ctx, rd, adopted, unattended, true)
	n += b.DrainRecoveredEffects(ctx, rd, adopted, unattended, false)
	return n
}

func (b *Broker) DrainRecoveredEffects(ctx context.Context, rd *brokerstate.Reading, adopted, unattended []ledger.Effect, workResultsOnly bool) int {
	// Delivery receipts deliberately leave their push pending. Share the beat's
	// single machine reading; standalone recovery reads lazily only if needed.
	settle := func(e ledger.Effect, why string) int {
		if e.Kind == brokerstate.EffectSessionDeliveryPush && e.State == ledger.EffectPending {
			if rd == nil {
				r := b.Read(ctx)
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
	return kind == brokerstate.EffectAssistantWorkCompleted || kind == brokerstate.EffectAssistantRootDelivered
}

func runPlanReviewDocument(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	if b.Outbox.RecordPlanReview == nil {
		return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "plan review document handler unavailable"}
	}
	if err := b.Outbox.RecordPlanReview(ctx, e.Subject); err != nil {
		log.Printf("orchestrator: task %s: plan review document could not be recorded: %v", e.Subject, err)
		return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: err.Error(), Err: err}
	}
	return brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "plan review document recorded"}
}

// runWorktree makes the checkout, or finds it already made — the branch at
// that path is the answer to "did the first attempt happen".
func runWorktree(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	var w brokerstate.WorktreeEffect
	if err := json.Unmarshal(e.Payload, &w); err != nil {
		return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "unreadable effect: " + err.Error()}
	}
	payload := func(extra map[string]any) json.RawMessage {
		body := map[string]any{"task": e.Subject, "path": w.Path, "branch": w.Branch}
		for k, v := range extra {
			body[k] = v
		}
		out, _ := json.Marshal(body)
		return out
	}
	if brokerstate.DirExists(w.Path) {
		if w.Detached {
			if entries, err := b.Resources.Git.Worktrees(ctx, w.Repository); err == nil {
				for _, entry := range entries {
					if filepath.Clean(entry.Path) == filepath.Clean(w.Path) && entry.Detached && entry.Head == w.Base {
						return brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "already there",
							Events: []ledger.Event{{Kind: "task.worktree.added", Subject: e.Subject, Payload: payload(map[string]any{"already": true})}}}
					}
				}
			}
			return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "the detached checkout path is taken by something else",
				Events: []ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(nil)}}}
		}
		if exists, known := b.Resources.Git.BranchExists(ctx, w.Repository, w.Branch); known && exists {
			return brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "already there",
				Events: []ledger.Event{{Kind: "task.worktree.added", Subject: e.Subject, Payload: payload(map[string]any{"already": true})}}}
		}
		return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "the checkout path is taken by something else",
			Events: []ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(nil)}}}
	}
	if w.Detached {
		if err := b.Resources.Git.AddDetachedWorktree(ctx, w.Repository, w.Path, w.Base); err != nil {
			return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: err.Error(),
				Events: []ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(map[string]any{"error": err.Error()})}}}
		}
		return brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "added",
			Events: []ledger.Event{{Kind: "task.worktree.added", Subject: e.Subject, Payload: payload(nil)}}}
	}
	if err := b.Resources.Git.AddWorktree(ctx, w.Repository, w.Path, w.Branch, w.Base); err != nil {
		return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: err.Error(),
			Events: []ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(map[string]any{"error": err.Error()})}}}
	}
	return brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "added",
		Events: []ledger.Event{{Kind: "task.worktree.added", Subject: e.Subject, Payload: payload(nil)}}}
}

// runCloseChild closes the pane this broker made only while it is still one of
// the panes of the session named for the task, or the iTerm2 session by the id
// iTerm2 gave back (see closeChild). A second attempt after a crash finds the
// pane or session gone and closes nothing.
func runCloseChild(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	var c brokerstate.CloseChildEffect
	if err := json.Unmarshal(e.Payload, &c); err != nil {
		return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "unreadable effect: " + err.Error()}
	}
	if c.WorkConversation != "" {
		r, _, err := b.Record(ctx, e.Subject)
		if err != nil {
			return brokerstate.EffectResult{DeferErr: err}
		}
		if r.BotWorker() && r.AssistantReview != nil && (r.AssistantReview.EndReason == brokerstate.AssistantReviewClosed ||
			r.AssistantReview.EndReason == brokerstate.AssistantReviewTimeout) {
			return brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "work_close_requires_audit"}
		}
	}
	if c.Backend == "owned" {
		return b.RunCloseOwnedChild(ctx, e, c)
	}
	if c.WorkConversation != "" {
		target, ok := b.SessionByTerminal(ctx, c.Pane)
		if ok && target.ConversationID != "" && target.ConversationID != c.WorkConversation {
			return brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "work_session_replaced"}
		}
		if c.Backend == "iterm" && (!ok || target.ConversationID == "") {
			return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "work_session_unconfirmed"}
		}
	}
	if b.Launcher == nil {
		return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "this daemon has no launcher"}
	}
	var (
		closed bool
		err    error
	)
	switch c.Backend {
	case "":
		closed, err = b.Launcher.CloseTmuxSession(ctx, c.Pane, c.Session)
	case "iterm":
		closer, ok := b.Launcher.(brokerstate.ItermCloser)
		if !ok {
			return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "this daemon cannot close an iTerm2 session"}
		}
		var before time.Time
		if c.Before > 0 {
			before = time.Unix(c.Before, 0)
		}
		closed, err = closer.CloseITermChild(ctx, c.Pane, before)
	default:
		return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "no close for a " + c.Backend + " child"}
	}
	body := map[string]any{"task": e.Subject, "pane": c.Pane, "session": c.Session, "closed": closed}
	if c.Backend != "" {
		body["backend"] = c.Backend
	}
	res := brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "closed"}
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

func runMessage(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	return outboxsvc.RunMessage(ctx, messageDelivery{b}, AssistantWorkMessageSourcePrefix, e)
}

type deadLetterEffect = outboxsvc.DeadLetterEffect

var (
	deadLetterText     = outboxsvc.DeadLetterText
	heldReasonLanguage = outboxsvc.HeldReasonLanguage
	heldReason         = outboxsvc.HeldReason
)

func runDeadLetterPush(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	return b.Outbox.RunDeadLetterPush(ctx, func(ctx context.Context, id string) (outboxsvc.DeadLetterTask, error) {
		r, _, err := b.Record(ctx, id)
		return outboxsvc.DeadLetterTask{ID: r.ID, Title: r.Title, State: string(r.State), RootTerminalID: r.RootTerminalID}, err
	}, e)
}

func (b *Broker) RunEffectFault(point string, e ledger.Effect) { b.Outbox.Fault(point, e) }
