package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
)

func (b *Broker) CollectAssistantReport(ctx context.Context, r brokerstate.Record) (bool, error) {
	if r.State != model.StateBriefed || (r.AwaitingDispatcher() && r.AssistantReview.Pending == "") || r.AssistantReviewExpired(b.Ledger.Now()) {
		return false, task.ErrNoResult
	}
	round := r.ExpectedReportRound()
	result, _, err := b.Ledger.Resources.Tasks.ReadReport(r.ID, round)
	if err != nil {
		if errors.Is(err, task.ErrNoResult) {
			return false, err
		}
		return false, fmt.Errorf("%w: %v", beatsvc.ErrResultUnreadable, err)
	}
	if result.ReportRound != round || !b.Beat.Authentic(ctx, r, result) {
		return false, beatsvc.ErrResultNotAuthentic
	}
	if len(result.ReportFiles) > 0 {
		meta, err := session.PersistReportFilesIn(b.Ledger.ReportFilesRoot(), filepath.Join("tasks", r.ID), result.ReportFiles)
		if err != nil {
			return false, beatsvc.ErrResultUnreadable
		}
		result.ReportFiles = meta
	}
	// A fast worker can report before the next inventory pass. Record its
	// conversation before a review turn can immediately send a follow-up.
	if r.ChildConversationID == "" {
		r = b.Dispatch.NoteChildConversation(ctx, b.Beat.Read(ctx), r)
	}
	result.Secret = ""
	var head brokerstate.BranchHead
	if r.Worktree != nil && !r.Worktree.Detached {
		head = b.Maintenance.DeliveryHead(ctx, r.Worktree)
	}
	payload, _ := json.Marshal(round)
	out, ids, err := b.Ledger.MutateTx(ctx, r.ID, "task.reported", func(_ ports.BrokerTaskTx, current *brokerstate.Record) ([]ledger.Effect, error) {
		if current.State.Terminal() {
			return nil, brokerstate.ErrAlreadyTerminal
		}
		if current.State != model.StateBriefed || current.ExpectedReportRound() != round ||
			(current.Result != nil && current.Result.ReportRound == round) || current.AssistantReviewExpired(b.Ledger.Now()) {
			return nil, brokerstate.ErrUnchanged
		}
		current.Result = &result
		current.ReportedInputRevision = botsvc.ConfirmReport(current.AssistantReview, result, current.WorkInputRevision, b.Ledger.Now())
		if head.Asked && current.Worktree != nil && current.Worktree.Branch == head.Branch {
			current.Worktree.Head = head.Commit
		}
		return []ledger.Effect{{Kind: botsvc.EffectAssistantWorkCompleted, Subject: r.ID, Payload: payload}}, nil
	})
	if err != nil {
		return false, err
	}
	b.RunRecorded(ctx, ids)
	if out.Result != nil && out.Result.ReportRound == round {
		return true, nil
	}
	return false, task.ErrNoResult
}

func (b *Broker) assistantRoundInstruction(r brokerstate.Record, round int) string {
	port := b.Dispatch.Port
	if port == 0 {
		port = 7727
	}
	dir := b.Ledger.Resources.Tasks.Path(r.ID)
	return botsvc.RoundInstruction(round, dir, b.Dispatch.FinishCommand(dir, port))
}

func (b *Broker) admitAssistantWorkMessage(ctx context.Context, expected brokerstate.Record, message outboxsvc.MessageEffect, event ledger.Event, receipt receipt.Key) ([]int64, error) {
	_, ids, err := b.Ledger.MutateTx(ctx, expected.ID, "task.work_message", func(tx ports.BrokerTaskTx, r *brokerstate.Record) ([]ledger.Effect, error) {
		requiresContinuation, err := botsvc.AdmitReviewMessage(r.BotReview(), expected.BotReview(), receipt.Key, b.Ledger.Now)
		if err != nil {
			return nil, err
		}
		if requiresContinuation {
			message.WorkContinuation = true
		}
		if err := tx.AppendEvent(event); err != nil {
			return nil, err
		}
		message.WorkTask, message.WorkRound = r.ID, r.ExpectedReportRound()
		payload, _ := json.Marshal(message)
		return []ledger.Effect{{Kind: outboxsvc.EffectMessage, Subject: message.Target, Payload: payload, Receipt: &receipt}}, nil
	})
	return ids, err
}

func (b *Broker) checkAssistantWorkMessage(ctx context.Context, m outboxsvc.MessageEffect, receipt *receipt.Key, target session.Session) *model.Refusal {
	r, _, err := b.Ledger.Record(ctx, m.WorkTask)
	if err != nil {
		ref := model.Refuse(http.StatusServiceUnavailable, "work_state_unavailable", "The work Session's current task state could not be read.")
		return &ref
	}
	return botsvc.CheckReviewMessage(r.BotReview(), botsvc.ReviewMessage{
		Finished: m.WorkFinished, Continuation: m.WorkContinuation, Round: m.WorkRound, Receipt: receipt,
	}, target, b.Ledger.Now)

}

func (b *Broker) finishAssistantContinuation(ctx context.Context, e ledger.Effect, m outboxsvc.MessageEffect, res outboxsvc.Result, answer *receipt.Answer) error {
	_, _, err := b.Ledger.MutateTx(ctx, m.WorkTask, "task.work_message.settled", func(tx ports.BrokerTaskTx, r *brokerstate.Record) ([]ledger.Effect, error) {
		if err := tx.FinishEffect(e.ID, res.State, res.Outcome, res.Events, answer); err != nil {
			return nil, err
		}
		if !botsvc.RecordReviewMessage(r.BotReview(), e.Receipt, res, m.WorkRound, b.Ledger.Now) {
			return nil, brokerstate.ErrUnchanged
		}
		return nil, nil
	})
	return err
}

// AssistantCloseWork settles a specific reported round so the audited close
// can proceed after landing, or settles the current one
// when round is 0. Repeating the same close returns the stored outcome,
// including after a restart.
func (b *Broker) AssistantCloseWork(ctx context.Context, actor pa.AssistantExecutionActor, id string, round int) (pa.WorkLink, error) {
	_, err := b.Bots.CurrentAssistantAuthority().Verify(ctx, actor, pa.DispatchWork)
	if err != nil {
		return pa.WorkLink{}, err
	}
	ctx, done := actor.WorkContext(ctx)
	defer done()
	if !model.IsTaskID(id) || round < 0 || round > pa.MaxWorkContinuations+1 {
		return pa.WorkLink{}, brokerstate.AssistantFailure(pa.Invalid, "work_report_round")
	}
	r, _, err := b.Ledger.Record(ctx, id)
	if model.IsNotFound(err) {
		// A Root has no task record: its work link carries the Root
		// Assignment id as task_id (AssistantRootLink).
		if a, rootErr := b.Coordination.RootAssignmentByID(ctx, id); rootErr == nil {
			return botsvc.CloseRoot(ctx, b.Bots, botsvc.RootClosePorts{
				Read: b.Coordination.RootAssignmentByID,
				RecordVanished: func(ctx context.Context, a model.RootAssignment) error {
					return b.Beat.RecordVanishedBotRoot(ctx, b.Beat.Read(ctx), a)
				},
				DeliveryPending: beatsvc.ErrRootDeliveryPending,
			}, actor, a)
		}
	}
	if err != nil {
		return pa.WorkLink{}, err
	}
	if !ownsAssistantCancel(r.AssistantOwner, actor) {
		return pa.WorkLink{}, brokerstate.AssistantFailure(pa.ScopeDenied, "work_owner")
	}
	if round == 0 {
		switch {
		case r.Result != nil && r.State.Terminal():
			round = r.Result.ReportRound
		case r.AssistantReview != nil:
			round = r.AssistantReview.Round
		}
	}
	closed := func(r brokerstate.Record) bool {
		if !r.State.Terminal() || r.Result == nil || r.Result.ReportRound != round {
			return false
		}
		if r.AssistantReview != nil && r.AssistantReview.EndReason == botsvc.ReviewClosed {
			return true
		}
		if r.CanAmendWorkClose() {
			return true
		}
		return r.BotWorker() && r.State == model.StateFailure &&
			(r.AssistantReview == nil || (r.AssistantReview.Pending == "" && !r.AssistantReview.DeliveryUnknown))
	}
	if closed(r) {
		return b.tryCloseSettledBotChild(ctx, r)
	}
	if r.State.Terminal() || r.AssistantReviewExpired(b.Ledger.Now()) {
		return pa.WorkLink{}, brokerstate.AssistantFailure(pa.Expired, "work_finished")
	}
	if r.AssistantReview == nil || !r.AwaitingDispatcher() {
		return pa.WorkLink{}, brokerstate.AssistantFailure(pa.WorkStillExecuting, "work_still_executing")
	}
	if r.AssistantReview.Round != round {
		return pa.WorkLink{}, botsvc.ErrReviewChanged
	}
	if r.AssistantReview.Pending != "" && !r.AssistantReview.DeliveryUnknown {
		return pa.WorkLink{}, brokerstate.AssistantFailure(pa.WorkStillExecuting, "work_still_executing")
	}
	if err := b.Bots.RecheckTurn(ctx, actor); err != nil {
		return pa.WorkLink{}, err
	}
	settled, ids, err := b.Dispatch.SettleGuarded(ctx, id, brokerstate.SettleState(r.Result.Status), "", nil, func(rec *brokerstate.Record) error {
		if rec.AssistantReviewExpired(b.Ledger.Now()) {
			return brokerstate.AssistantFailure(pa.Expired, "work_finished")
		}
		if !rec.AwaitingDispatcher() {
			return brokerstate.AssistantFailure(pa.WorkStillExecuting, "work_still_executing")
		}
		if rec.AssistantReview.Round != round {
			return botsvc.ErrReviewChanged
		}
		if rec.AssistantReview.Pending != "" && !rec.AssistantReview.DeliveryUnknown {
			return brokerstate.AssistantFailure(pa.WorkStillExecuting, "work_still_executing")
		}
		rec.AssistantReview.EndReason = botsvc.ReviewClosed
		return nil
	})
	if errors.Is(err, brokerstate.ErrAlreadyTerminal) {
		if closed(settled) {
			return b.tryCloseSettledBotChild(ctx, settled)
		}
		return pa.WorkLink{}, brokerstate.AssistantFailure(pa.Expired, "work_finished")
	}
	if err != nil {
		return pa.WorkLink{}, err
	}
	b.RunRecorded(ctx, ids)
	return b.tryCloseSettledBotChild(ctx, settled)
}

// AssistantCancelWork stops a live Bot-dispatched child task (or Bot-opened
// Root), preserves any branch commits as a pending landing, releases claims,
// closes the worker's terminal or owned ACP session, and is idempotent on
// repeat cancellation by the same owning Bot.
func (b *Broker) AssistantCancelWork(ctx context.Context, actor pa.AssistantExecutionActor, id, reason, key string) (pa.WorkLink, error) {
	current, err := b.Bots.CurrentAssistantAuthority().Verify(ctx, actor, pa.DispatchWork)
	if err != nil {
		return pa.WorkLink{}, err
	}
	ctx, done := actor.WorkContext(ctx)
	defer done()
	if !model.IsTaskID(id) {
		return pa.WorkLink{}, brokerstate.AssistantFailure(pa.Invalid, "task_id")
	}
	reason = strings.Join(strings.Fields(reason), " ")
	if reason == "" || len(reason) > dispatchsvc.CancelReasonLimit {
		return pa.WorkLink{}, brokerstate.AssistantFailure(pa.Invalid, "cancel_reason")
	}
	key = strings.TrimSpace(key)
	if len(key) > dispatchsvc.CancelKeyLimit {
		return pa.WorkLink{}, brokerstate.AssistantFailure(pa.Invalid, "idempotency_key")
	}
	r, _, err := b.Ledger.Record(ctx, id)
	if model.IsNotFound(err) {
		if a, rootErr := b.Coordination.RootAssignmentByID(ctx, id); rootErr == nil {
			return botsvc.CancelRoot(ctx, b.Bots, b.Coordination.CancelRootAssignment, actor, a, reason)
		}
	}
	if err != nil {
		return pa.WorkLink{}, err
	}
	if !ownsAssistantCancel(r.AssistantOwner, actor) {
		return pa.WorkLink{}, brokerstate.AssistantFailure(pa.ScopeDenied, "work_owner")
	}
	if r.Gate != nil || r.Kind == brokerstate.TaskKindVerificationGate {
		return pa.WorkLink{}, brokerstate.AssistantFailure(pa.ScopeDenied, "gate_task_not_cancellable")
	}
	by := brokerstate.BotCancelBy(actor.Fence.Key)
	if r.State.Terminal() {
		if isBotCancelledReplay(r, by, key) {
			return AssistantWorkSnapshotOf(r).Link, nil
		}
		return pa.WorkLink{}, brokerstate.AssistantFailure(pa.Expired, "work_finished")
	}
	if err := b.Bots.RecheckTurn(ctx, actor); err != nil {
		return pa.WorkLink{}, err
	}
	who := strings.TrimSpace(current.BotName)
	if who == "" {
		who = "its Bot"
	} else {
		who = "Bot " + who
	}
	verdict := "Cancelled by " + who + ": " + reason
	var stop []ledger.Effect
	if r.Callback != nil {
		stop = []ledger.Effect{dispatchsvc.CallbackStopEffect(r)}
	} else {
		stopped, stopErr := b.Coordination.StopChildBeforeCancel(ctx, r)
		if stopErr != nil {
			// Stop was not confirmed: keep the task live and its claims intact.
			return pa.WorkLink{}, brokerstate.AssistantFailure(pa.OutcomeUnknown, "work_cancel_stop_unconfirmed")
		}
		if !stopped {
			stop = b.Beat.CloseChild(r, r.ChildTerminalID != "")
		}
	}
	settled, ids, err := b.Dispatch.SettleWith(ctx, id, model.StateCancelled, verdict, nil, func(rec *brokerstate.Record) {
		rec.Cancellation = &brokerstate.Cancellation{By: by, Key: key}
		if rec.AssistantReview != nil {
			rec.AssistantReview.EndReason = botsvc.ReviewCancelled
			rec.AssistantReview.Pending = ""
		}
	}, stop...)
	if errors.Is(err, brokerstate.ErrAlreadyTerminal) {
		now, _, rerr := b.Ledger.Record(ctx, id)
		if rerr != nil {
			return pa.WorkLink{}, rerr
		}
		if isBotCancelledReplay(now, by, key) {
			return AssistantWorkSnapshotOf(now).Link, nil
		}
		return pa.WorkLink{}, brokerstate.AssistantFailure(pa.Expired, "work_finished")
	}
	if err != nil {
		return pa.WorkLink{}, err
	}
	b.RunRecorded(ctx, ids)
	return AssistantWorkSnapshotOf(settled).Link, nil
}

func isBotCancelledReplay(r brokerstate.Record, by, key string) bool {
	if r.State != model.StateCancelled || r.Cancellation == nil || r.Cancellation.By != by {
		return false
	}
	return key == "" || r.Cancellation.Key == "" || r.Cancellation.Key == key
}

// tryCloseSettledBotChild checks whether a dispatcher-closed child is already
// landed, abandoned, or wrote nothing, asks the audited closer to close its
// Session without waiting for the idle sweep, and removes its clean managed
// worktree. Unlanded or dirty worktrees remain open.
func (b *Broker) tryCloseSettledBotChild(ctx context.Context, r brokerstate.Record) (pa.WorkLink, error) {
	if !r.BotWorker() || (r.State != model.StateSuccess && r.State != model.StateFailure) {
		return AssistantWorkSnapshotOf(r).Link, nil
	}
	if r.Landing != nil && r.Landing.State == model.LandingPending {
		b.Maintenance.DetectLandingsFor(ctx, []string{r.ID})
		if latest, _, err := b.Ledger.Record(ctx, r.ID); err == nil {
			r = latest
		}
	}
	if r.Landing != nil && r.Landing.State == model.LandingPending &&
		b.Ledger.Resources.Git != nil && r.Worktree != nil && !r.Worktree.Detached &&
		r.Worktree.Head != "" && r.Worktree.Base != "" && r.Worktree.Head != r.Worktree.Base {
		if deleted, code := b.proveChildBranch(ctx, r.Worktree, r.Worktree.Head); deleted && code == "" {
			if target, tcode := b.workAutoCloseTarget(ctx, r.Worktree.Repository); tcode == "" &&
				b.proveChildCheckoutOrRemoved(ctx, r.Worktree.Repository, r.Worktree.Path, target, r.Worktree.Head) == "" {
				if landed, err := b.Maintenance.ApplyLanding(ctx, r.ID, brokerstate.LandingRequest{
					State:   string(model.LandingLanded),
					Target:  target,
					Commit:  r.Worktree.Head,
					Note:    "recorded by the broker: the reported delivery commit is already on the target after the branch was removed",
					Machine: true,
				}); err == nil {
					r = landed
				}
			}
		}
	}
	canAutoNothingToLand := r.Result != nil && (r.State == model.StateFailure ||
		(r.Result.Status == "success" && session.ReportCloseAllowsCheck(r.Result.CloseDecision())))
	if (r.Landing == nil || r.Landing.State == model.LandingPending) &&
		b.Ledger.Resources.Git != nil && r.Worktree != nil &&
		canAutoNothingToLand &&
		b.Maintenance.NothingToLandRefusal(ctx, r) == "" {
		note := "dispatcher closed without repository changes"
		if r.State == model.StateFailure {
			note = "dispatcher closed failed task without repository changes"
		}
		if landed, err := b.Maintenance.ApplyLanding(ctx, r.ID, brokerstate.LandingRequest{
			State:   string(model.LandingNothingToLand),
			Note:    note,
			Machine: true,
		}); err == nil {
			r = landed
		}
	}
	link := AssistantWorkSnapshotOf(r).Link
	closeBotChild := b.Bots.CloseBotChildFn()
	if closeBotChild == nil || r.ChildTerminalID == "" || r.ChildConversationID == "" {
		return link, nil
	}
	if !brokerstate.ChildExplicitCloseSettledLanding(r) {
		field := "work_landing_pending"
		if r.Worktree != nil && b.Ledger.Resources.Git != nil {
			if target, code := b.workAutoCloseTarget(ctx, r.Worktree.Repository); code == "" {
				if _, statErr := os.Stat(r.Worktree.Path); statErr == nil {
					if code := b.proveCleanTargetCheckout(ctx, r.Worktree.Repository, r.Worktree.Path, target, ""); code != "" {
						field = code
					}
				} else if errors.Is(statErr, os.ErrNotExist) && r.Worktree.Head != "" {
					if code := proveCommitsOnTarget(ctx, b.Ledger.Resources.Git, r.Worktree.Repository, target, r.Worktree.Head); code != "" {
						field = code
					}
				}
			}
		}
		return link, brokerstate.AssistantFailure(pa.ReadOnly, field)
	}
	if code := b.ProveWorkAutoCloseChild(ctx, r); code != "" {
		return link, brokerstate.AssistantFailure(pa.ReadOnly, code)
	}
	if err := closeBotChild(ctx, r); err != nil {
		var refusal *botsvc.BotRootCloseRefusal
		if errors.As(err, &refusal) && refusal.Code == "close_scheduled" {
			link.CloseScheduled = true
			link.CloseBlocker = ""
			return link, nil
		}
		if errors.As(err, &refusal) && refusal.Field != "" {
			return link, brokerstate.AssistantFailure(pa.ReadOnly, refusal.Field)
		}
		return link, err
	}
	if r.ChildCloseScheduled() {
		if err := b.ClearBotChildClose(context.WithoutCancel(ctx), r.ID, r.CloseRequestedFor); err != nil {
			return link, brokerstate.AssistantFailure(pa.OutcomeUnknown, "work_close_unconfirmed")
		}
		link.CloseScheduled = false
	}
	link.CloseBlocker = ""
	b.RemoveClosedBotChildWorktree(ctx, r)

	return link, nil
}

func assistantWorkerGone(rd brokerstate.Reading, r brokerstate.Record) bool {
	s, present := rd.Session(r.ChildTerminalID)
	return r.ChildConversationID != "" && (present && s.IsAssistant() && s.ConversationID != "" && !brokerstate.SameAssistantWorkSession(r, s) ||
		(!present || !s.IsAssistant()) && rd.SourceComplete(r.ChildBackend))
}

// TendAssistantReview uses only conclusive observations to close a lost
// worker. A restart or an incomplete terminal inventory proves nothing.
func (b *Broker) TendAssistantReview(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record) (bool, bool) {
	if r.AssistantReview == nil {
		return false, false
	}
	expired := r.AssistantReviewExpired(b.Ledger.Now())
	gone := assistantWorkerGone(rd, r)
	if !expired && !gone {
		return false, false
	}
	state, reason, why := model.StateFailure, botsvc.ReviewSessionEnded, "The work Session ended before the dispatcher closed the task. / 工作 Session 在派工者關閉任務前已結束。"
	if expired {
		state, reason, why = model.StateTimeout, botsvc.ReviewTimeout, "The dispatcher review window expired. / 派工者的覆核期限已到。"
	}
	if r.AwaitingDispatcher() && r.AssistantReview.Pending == "" {
		state, why = brokerstate.SettleState(r.Result.Status), ""
	}
	_, ids, err := b.Dispatch.SettleGuarded(ctx, r.ID, state, why, nil, func(current *brokerstate.Record) error {
		if current.AssistantReview.Round != r.AssistantReview.Round ||
			current.AssistantReview.Pending != r.AssistantReview.Pending ||
			current.AwaitingDispatcher() != r.AwaitingDispatcher() ||
			current.ChildConversationID != r.ChildConversationID || current.ChildTerminalID != r.ChildTerminalID ||
			expired && !current.AssistantReviewExpired(b.Ledger.Now()) {
			return botsvc.ErrReviewChanged
		}
		current.AssistantReview.EndReason = reason
		return nil
	})
	if err != nil {
		beatsvc.LogWorkerPreservationFailure(r.ID, err)
		// This feature owns its deadlines even when this attempt loses a race.
		return true, false
	}
	b.RunRecorded(ctx, ids)
	return true, expired
}
