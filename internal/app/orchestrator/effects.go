package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/terminal"
	"github.com/sainteye/clawdline/internal/productcopy"
)

func (b *Broker) effectHooks() outboxsvc.EffectHooks {
	rootReaders := botsvc.RootReminderReaders{Assignment: b.Coordination.RootAssignmentByID, ResolveOpener: b.ResolveRootOpener}
	var retractStore botsvc.EffectReader
	if b.Ledger.Store != nil {
		if b.Ledger.Store.Events != nil {
			rootReaders.Events = b.Ledger.Store.Events.LatestEvents
		}
		retractStore = b.Ledger.Store.Outbox
	}
	botHost := botsvc.EffectHost{
		Push: botsvc.PushDelivery{Port: b.Ledger.Outbox.Notifications, Language: func() string {
			if lang, ok := b.Ledger.BotReplyLanguageSetting(); ok {
				return productcopy.Resolve(lang)
			}
			return b.Host.NotificationLanguage()
		}},
		RetractStore: retractStore,
		WorkDelivery: b.botWorkDelivery,
		RootReaders:  rootReaders,
		WorkerView: func(ctx context.Context, id string) (botsvc.WorkerReminderView, error) {
			r, _, err := b.Ledger.Record(ctx, id)
			return workerReminderView(r), err
		},
		Now: b.Ledger.Now,
	}
	return outboxsvc.EffectHooks{
		Handler: func(kind string) (outboxsvc.Handler, bool) {
			if h, ok := b.Ledger.Outbox.PushHandler(kind); ok {
				return h, true
			}
			if h, ok := b.Bots.EffectHandler(kind, botHost); ok {
				return h, true
			}
			return b.brokerEffectHandler(kind)
		},
		Finish: func(ctx context.Context, e ledger.Effect, res outboxsvc.Result, answer *receipt.Answer) (bool, error) {
			var message outboxsvc.MessageEffect
			if e.Kind == outboxsvc.EffectMessage && json.Unmarshal(e.Payload, &message) == nil && message.WorkContinuation {
				return true, b.finishAssistantContinuation(ctx, e, message, res, answer)
			}
			return false, nil
		},
		RunTimeout: func(kind string) time.Duration {
			if kind == dispatchsvc.EffectCallbackStart && b.Ledger.Resources.Managed != nil {
				return beatsvc.ReclaimDeadline
			}
			return 0
		},
		Now:        b.Ledger.Now,
		RetryDelay: brokerstate.DeferredEffectRetryLimit,
	}
}

func (b *Broker) brokerEffectHandler(kind string) (outboxsvc.Handler, bool) {
	switch kind {
	case brokerstate.EffectWorktree:
		return outboxsvc.Handler{Idempotent: true, Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			state, outcome, events := b.Ledger.Resources.RunWorktreeEffect(ctx, e)
			return outboxsvc.Result{State: state, Outcome: outcome, Events: events}
		}}, true
	case brokerstate.EffectCloseChild:
		return outboxsvc.Handler{Idempotent: true, Run: b.runCloseChild}, true
	case brokerstate.EffectPlanReviewDocument:
		return outboxsvc.Handler{Idempotent: true, Run: b.Ledger.Outbox.RunPlanReviewDocument}, true
	// Codex answers a second archive by finding the first.
	case outboxsvc.EffectArchiveConversation:
		return outboxsvc.Handler{Idempotent: true, Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return b.Ledger.Outbox.RunArchiveConversation(ctx, e, outboxsvc.ArchiveHost{
				Task: func(ctx context.Context, taskID string) (outboxsvc.ArchiveTask, error) {
					r, _, err := b.Ledger.Record(ctx, taskID)
					return brokerstate.ArchiveTask(r), err
				},
				Read: func(ctx context.Context) outboxsvc.TerminalReading { return outboxReading(b.Beat.Read(ctx)) },
				MarkArchived: func(ctx context.Context, taskID, conversation string, at time.Time) error {
					_, err := b.Ledger.Mutate(ctx, taskID, "task.child.conversation.archived", func(t *brokerstate.Record) error {
						if t.ChildConversationID != conversation || !t.ChildConversationArchivedAt.IsZero() {
							return brokerstate.ErrUnchanged
						}
						t.ChildConversationArchivedAt = at
						return nil
					})
					return err
				},
				Now: b.Ledger.Now,
			})
		}}, true
	case outboxsvc.EffectMessage, dispatchsvc.EffectHandoffReceipt:
		return outboxsvc.Handler{Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return outboxsvc.RunMessage(ctx, messageDelivery{b}, botsvc.AssistantWorkMessageSourcePrefix, e)
		}}, true
	case dispatchsvc.EffectCallbackStart:
		return outboxsvc.Handler{Idempotent: true, Run: b.Dispatch.RunCallbackStart}, true
	case dispatchsvc.EffectCallbackStop:
		return outboxsvc.Handler{Idempotent: true, Run: b.Dispatch.RunCallbackStop}, true
	case botsvc.EffectAssistantRootDelivered:
		return outboxsvc.Handler{Idempotent: true, Run: b.Coordination.RunAssistantRootDelivered}, true
	case brokerstate.EffectAssistantRootClosed:
		return outboxsvc.Handler{Idempotent: true, Run: b.Coordination.RunAssistantRootClosed}, true
	case brokerstate.EffectAssistantRootReconciled:
		return outboxsvc.Handler{Idempotent: true, Run: b.Coordination.RunAssistantRootReconciled}, true
	// A push cannot be asked afterwards whether it arrived, so a recovery
	// never sends one a second time.
	case outboxsvc.EffectDeadLetterPush:
		return outboxsvc.Handler{Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return b.Ledger.Outbox.RunDeadLetterPush(ctx, func(ctx context.Context, id string) (outboxsvc.DeadLetterTask, error) {
				r, _, err := b.Ledger.Record(ctx, id)
				return outboxsvc.DeadLetterTask{ID: r.ID, Title: r.Title, State: string(r.State), RootTerminalID: r.RootTerminalID}, err
			}, e)
		}}, true
	case brokerstate.EffectWaitDelivery:
		return outboxsvc.Handler{Run: b.Coordination.RunWaitDelivery}, true
	case brokerstate.EffectPauseDelivery:
		return outboxsvc.Handler{Run: b.Beat.RunPauseDelivery}, true
	default:
		return outboxsvc.Handler{}, false
	}
}

func (b *Broker) RunRecorded(ctx context.Context, ids []int64) []outboxsvc.Result {
	return b.Ledger.Outbox.RunRecorded(ctx, b.Ledger.Store.EffectStore(), b.effectHooks(), ids)
}

// RecoverEffects settles the effects nobody is attending to, and settles each
// one exactly once: an effect never attempted is run now; one attempted and
// unfinished is run again only when its handler can tell whether the first
// attempt happened, and is otherwise recorded `unknown` — with the request it
// answered told so — rather than done twice. It answers how many it settled.
//
// Two sets, for two different ways of being unattended:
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
	adopted, unattended := b.Ledger.Outbox.CollectRecoverable(ctx, b.Ledger.Store.EffectStore(), b.Ledger.Now)
	n := b.DrainRecoveredEffects(ctx, nil, adopted, unattended, true)
	n += b.DrainRecoveredEffects(ctx, nil, adopted, unattended, false)
	return n
}

func (b *Broker) DrainRecoveredEffects(ctx context.Context, rd *brokerstate.Reading, adopted, unattended []ledger.Effect, workResultsOnly bool) int {
	// Delivery receipts deliberately leave their push pending. Share the beat's
	// single machine reading; standalone recovery reads lazily only if needed.
	hooks := b.effectHooks()
	settle := func(e ledger.Effect, why string) int {
		if e.Kind == outboxsvc.EffectSessionDeliveryPush && e.State == ledger.EffectPending {
			if rd == nil {
				r := b.Beat.Read(ctx)
				rd = &r
			}
			return b.Ledger.Outbox.SettleDeliveryPush(ctx, b.Ledger.Store.EffectStore(), hooks, e, outboxReading(*rd))
		}
		if b.Bots.HoldBotDecisionPush(e, b.Ledger.Now, MaxBotViewingHoldSeconds*time.Second) {
			return 0 // Left pending; the next beat looks again.
		}
		return b.Ledger.Outbox.Settle(ctx, b.Ledger.Store.EffectStore(), hooks, e, why)
	}
	seen := make(map[int64]bool, len(adopted)+len(unattended))
	n := 0
	// Prioritize finished work-result effects across BOTH adopted (post-restart)
	// and unattended effects before slower proactive reminders.
	for _, e := range adopted {
		if isWorkResultEffect(e.Kind) != workResultsOnly || seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		n += settle(e, "The broker that began this effect stopped before it recorded the outcome, "+
			"and this kind cannot find out whether it happened; it is not repeated.")
	}
	for _, e := range unattended {
		if isWorkResultEffect(e.Kind) != workResultsOnly || seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		n += settle(e, "The request that recorded this effect went away while it was being carried "+
			"out, and this kind cannot find out whether it happened; it is not repeated.")
	}
	return n
}

func isWorkResultEffect(kind string) bool {
	return kind == botsvc.EffectAssistantWorkCompleted || kind == botsvc.EffectAssistantRootDelivered
}

// runCloseChild closes the pane this broker made only while it is still one of
// the panes of the session named for the task, or the iTerm2 session by the id
// iTerm2 gave back (see closeChild). A second attempt after a crash finds the
// pane or session gone and closes nothing.
func (b *Broker) runCloseChild(ctx context.Context, e ledger.Effect) outboxsvc.Result {
	var c brokerstate.CloseChildEffect
	if err := json.Unmarshal(e.Payload, &c); err != nil {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "unreadable effect: " + err.Error()}
	}
	if c.WorkConversation != "" {
		r, _, err := b.Ledger.Record(ctx, e.Subject)
		if err != nil {
			return outboxsvc.Result{DeferErr: err}
		}
		if r.BotWorker() && r.AssistantReview != nil && (r.AssistantReview.EndReason == botsvc.ReviewClosed ||
			r.AssistantReview.EndReason == botsvc.ReviewTimeout) {
			return outboxsvc.Result{State: ledger.EffectDone, Outcome: "work_close_requires_audit"}
		}
	}
	if c.Backend == "owned" {
		result := b.Dispatch.RunCloseOwnedChild(ctx, e, c)
		if result.State == ledger.EffectDone && result.Outcome == "closed" {
			b.forgetClosedChildBrowser(ctx, e.Subject, c)
		}
		return result
	}
	if c.WorkConversation != "" {
		target, ok := b.Host.SessionByTerminal(ctx, c.Pane)
		if ok && target.ConversationID != "" && target.ConversationID != c.WorkConversation {
			return outboxsvc.Result{State: ledger.EffectDone, Outcome: "work_session_replaced"}
		}
		if c.Backend == "iterm" && (!ok || target.ConversationID == "") {
			return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "work_session_unconfirmed"}
		}
	}
	if b.Host.Launcher == nil {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "this daemon has no launcher"}
	}
	var (
		closed bool
		err    error
	)
	switch c.Backend {
	case "":
		closed, err = b.Host.Launcher.CloseTmuxSession(ctx, c.Pane, c.Session)
	case "iterm":
		closer, ok := b.Host.Launcher.(brokerstate.ItermCloser)
		if !ok {
			return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "this daemon cannot close an iTerm2 session"}
		}
		var before time.Time
		if c.Before > 0 {
			before = time.Unix(c.Before, 0)
		}
		closed, err = closer.CloseITermChild(ctx, c.Pane, before)
	default:
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "no close for a " + c.Backend + " child"}
	}
	body := map[string]any{"task": e.Subject, "pane": c.Pane, "session": c.Session, "closed": closed}
	if c.Backend != "" {
		body["backend"] = c.Backend
	}
	res := outboxsvc.Result{State: ledger.EffectDone, Outcome: "closed"}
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
	if closed && err == nil {
		b.forgetClosedChildBrowser(ctx, e.Subject, c)
	}
	payload, _ := json.Marshal(body)
	res.Events = []ledger.Event{{Kind: "task.child.closed", Subject: e.Subject, Payload: payload}}
	return res
}

type deadLetterEffect = outboxsvc.DeadLetterEffect

var (
	deadLetterText     = outboxsvc.DeadLetterText
	heldReasonLanguage = outboxsvc.HeldReasonLanguage
	heldReason         = outboxsvc.HeldReason
)

func (b *Broker) forgetClosedChildBrowser(ctx context.Context, task string, c brokerstate.CloseChildEffect) {
	if b.ForgetClosedBrowserSession == nil {
		return
	}
	row, _, err := b.Ledger.Record(ctx, task)
	if err == nil && row.ChildTerminalID == c.Pane && row.ChildConversationID != "" &&
		(c.WorkConversation == "" || c.WorkConversation == row.ChildConversationID) {
		b.ForgetClosedBrowserSession(row.ChildConversationID)
	}
}
