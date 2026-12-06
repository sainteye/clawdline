package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// AssistantReview is admitted once, with a new Bot child. The current round
// awaits the dispatcher when that same round already has a collected result.
type AssistantReview struct {
	Round           int       `json:"round"`
	ReportedAt      time.Time `json:"reported_at,omitzero"`
	RoundStartedAt  time.Time `json:"round_started_at,omitzero"`
	EndReason       string    `json:"end_reason,omitempty"`
	Pending         string    `json:"pending,omitempty"`
	DeliveryUnknown bool      `json:"delivery_unknown,omitempty"`
}

const (
	assistantReviewClosed       = "closed"
	assistantReviewCancelled    = "cancelled"
	assistantReviewTimeout      = "timed_out"
	assistantReviewSessionEnded = "session_ended"
)

func (b *Broker) assistantContinuationEnabled() bool {
	values, err := nextconfig.Open(b.Dir).Read()
	if err != nil {
		return false
	}
	enabled, configured := values.Bool("bot_work_continuation")
	return !configured || enabled
}

func (r Record) awaitingDispatcher() bool {
	return r.State == StateBriefed && r.AssistantReview != nil &&
		r.Result != nil && r.Result.ReportRound == r.AssistantReview.Round
}

func (r Record) assistantReviewDeadline() time.Time {
	if r.awaitingDispatcher() && r.AssistantReview.Pending == "" && !r.AssistantReview.ReportedAt.IsZero() {
		return r.AssistantReview.ReportedAt.Add(pa.WorkDispatcherWaitLimit)
	}
	return time.Time{}
}

func (r Record) assistantReviewExpired(now time.Time) bool {
	due := r.assistantReviewDeadline()
	return !due.IsZero() && !now.Before(due)
}

func (r Record) expectedReportRound() int {
	if r.AssistantReview.Pending != "" {
		return r.AssistantReview.Round + 1
	}
	return r.AssistantReview.Round
}

func (b *Broker) collectAssistantReport(ctx context.Context, r Record) (bool, error) {
	if r.State != StateBriefed || (r.awaitingDispatcher() && r.AssistantReview.Pending == "") || r.assistantReviewExpired(b.now()) {
		return false, taskdir.ErrNoResult
	}
	round := r.expectedReportRound()
	result, _, err := b.Tasks.ReadReport(r.ID, round)
	if err != nil {
		if errors.Is(err, taskdir.ErrNoResult) {
			return false, err
		}
		return false, fmt.Errorf("%w: %v", errResultUnreadable, err)
	}
	if result.ReportRound != round || !b.authentic(ctx, r, result) {
		return false, errResultNotAuthentic
	}
	if len(result.ReportFiles) > 0 {
		meta, err := session.PersistReportFilesIn(b.reportFilesRoot(), filepath.Join("tasks", r.ID), result.ReportFiles)
		if err != nil {
			return false, errResultUnreadable
		}
		result.ReportFiles = meta
	}
	// A fast worker can report before the next inventory pass. Record its
	// conversation before a review turn can immediately send a follow-up.
	if r.ChildConversationID == "" {
		r = b.noteChildConversation(ctx, b.read(ctx), r)
	}
	result.Secret = ""
	var head branchHead
	if r.Worktree != nil && !r.Worktree.Detached {
		head = b.deliveryHead(ctx, r.Worktree)
	}
	payload, _ := json.Marshal(round)
	out, ids, err := b.mutateTx(ctx, r.ID, "task.reported", func(_ *store.Tx, current *Record) ([]store.Effect, error) {
		if current.State.Terminal() {
			return nil, errAlreadyTerminal
		}
		if current.State != StateBriefed || current.expectedReportRound() != round ||
			(current.Result != nil && current.Result.ReportRound == round) || current.assistantReviewExpired(b.now()) {
			return nil, errUnchanged
		}
		current.Result = &result
		current.ReportedInputRevision = r.WorkInputRevision
		if result.CloseInputRevision != nil && *result.CloseInputRevision <= r.WorkInputRevision {
			current.ReportedInputRevision = *result.CloseInputRevision
		}
		current.AssistantReview.Round = round
		current.AssistantReview.Pending = ""
		current.AssistantReview.DeliveryUnknown = false
		current.AssistantReview.RoundStartedAt = time.Time{}
		current.AssistantReview.ReportedAt = b.now()
		if head.asked && current.Worktree != nil && current.Worktree.Branch == head.branch {
			current.Worktree.Head = head.commit
		}
		return []store.Effect{{Kind: EffectAssistantWorkCompleted, Subject: r.ID, Payload: payload}}, nil
	})
	if err != nil {
		return false, err
	}
	b.runRecorded(ctx, ids)
	if out.Result != nil && out.Result.ReportRound == round {
		return true, nil
	}
	return false, taskdir.ErrNoResult
}

func sameAssistantWorkSession(r Record, s session.Session) bool {
	return r.ChildConversationID != "" && r.ChildTerminalID == s.ID && r.ChildConversationID == s.ConversationID &&
		r.Assistant == string(s.Assistant) && s.IsAssistant()
}

func (b *Broker) assistantRoundInstruction(r Record, round int) string {
	port := b.Port
	if port == 0 {
		port = 7727
	}
	dir := b.Tasks.Path(r.ID)
	return fmt.Sprintf("Work round %d. Write report-%d.json.tmp in %s using the result format from CHILD.md, then run %s --report-round %d. End your turn after reporting and wait for the dispatcher. / 第 %d 輪。請依 CHILD.md 的格式寫回報草稿，執行上述指令後結束本輪並等待派工者。",
		round, round, dir, b.finishCommand(dir, port), round, round)
}

func (b *Broker) admitAssistantWorkMessage(ctx context.Context, expected Record, message messageEffect, event store.Event, receipt store.ReceiptKey) ([]int64, error) {
	_, ids, err := b.mutateTx(ctx, expected.ID, "task.work_message", func(tx *store.Tx, r *Record) ([]store.Effect, error) {
		if r.State.Terminal() || r.assistantReviewExpired(b.now()) {
			return nil, assistantFailure(pa.Expired, "work_finished")
		}
		if r.State != StateBriefed || r.AssistantReview.Round != expected.AssistantReview.Round ||
			r.awaitingDispatcher() != expected.awaitingDispatcher() ||
			r.ChildTerminalID != expected.ChildTerminalID || r.ChildConversationID != expected.ChildConversationID {
			return nil, errAssistantReviewChanged
		}
		if r.AssistantReview.Pending != "" {
			return nil, assistantFailure(pa.OutcomeUnknown, "work_continuation_pending")
		}
		if r.awaitingDispatcher() {
			r.AssistantReview.Pending = receipt.Key
			r.AssistantReview.RoundStartedAt = b.now()
			message.WorkContinuation = true
		}
		if err := tx.AppendEvent(event); err != nil {
			return nil, err
		}
		message.WorkTask, message.WorkRound = r.ID, r.expectedReportRound()
		payload, _ := json.Marshal(message)
		return []store.Effect{{Kind: EffectMessage, Subject: message.Target, Payload: payload, Receipt: &receipt}}, nil
	})
	return ids, err
}

func (b *Broker) checkAssistantWorkMessage(ctx context.Context, m messageEffect, receipt *store.ReceiptKey, target session.Session) *Refusal {
	r, _, err := b.Record(ctx, m.WorkTask)
	if err != nil {
		ref := refuse(http.StatusServiceUnavailable, "work_state_unavailable", "The work Session's current task state could not be read.")
		return &ref
	}
	if m.WorkFinished && r.State.Terminal() && sameAssistantWorkSession(r, target) {
		return nil
	}
	if r.State.Terminal() || r.assistantReviewExpired(b.now()) {
		ref := refuse(http.StatusConflict, "work_finished", "The work Session's task has ended.")
		return &ref
	}
	if !sameAssistantWorkSession(r, target) {
		ref := refuse(http.StatusNotFound, "target_not_found", "The original work Session is no longer at that terminal.")
		return &ref
	}
	if r.State != StateBriefed || r.AssistantReview == nil || r.expectedReportRound() != m.WorkRound ||
		(m.WorkContinuation && (receipt == nil || r.AssistantReview.Pending != receipt.Key)) ||
		(!m.WorkContinuation && r.awaitingDispatcher()) {
		ref := refuse(http.StatusConflict, "work_report_round", "The work Session is now in a different round or has already reported.")
		return &ref
	}
	return nil
}

func (b *Broker) finishAssistantContinuation(ctx context.Context, e store.Effect, m messageEffect, res effectResult, answer *store.ReceiptAnswer) error {
	_, _, err := b.mutateTx(ctx, m.WorkTask, "task.work_message.settled", func(tx *store.Tx, r *Record) ([]store.Effect, error) {
		if err := tx.FinishEffect(e.ID, res.state, res.outcome, res.events, answer); err != nil {
			return nil, err
		}
		if r.State.Terminal() || r.AssistantReview == nil || e.Receipt == nil || r.AssistantReview.Pending != e.Receipt.Key {
			return nil, errUnchanged
		}
		switch {
		case res.stage == StageDelivered:
			r.AssistantReview.Round = m.WorkRound
			r.AssistantReview.RoundStartedAt = b.now()
		case !res.unsent:
			// A crash or an uncertain write keeps the original key protected.
			// The next signed report can still prove the worker received it.
			r.AssistantReview.DeliveryUnknown = true
			if r.AssistantReview.RoundStartedAt.IsZero() {
				r.AssistantReview.RoundStartedAt = b.now()
			}
			return nil, nil
		default:
			r.AssistantReview.RoundStartedAt = time.Time{}
		}
		r.AssistantReview.Pending = ""
		r.AssistantReview.DeliveryUnknown = false
		return nil, nil
	})
	return err
}

// AssistantCloseWork settles a specific reported round so the audited close
// can proceed after landing, or settles the current one
// when round is 0. Repeating the same close returns the stored outcome,
// including after a restart.
func (b *Broker) AssistantCloseWork(ctx context.Context, actor pa.AssistantExecutionActor, id string, round int) (pa.WorkLink, error) {
	current, err := b.assistantAuthority().verify(ctx, actor, pa.DispatchWork)
	if err != nil {
		return pa.WorkLink{}, err
	}
	ctx, done := actor.WorkContext(ctx)
	defer done()
	if !IsTaskID(id) || round < 0 || round > pa.MaxWorkContinuations+1 {
		return pa.WorkLink{}, assistantFailure(pa.Invalid, "work_report_round")
	}
	r, _, err := b.Record(ctx, id)
	if isNotFound(err) {
		// A Root has no task record: its work link carries the Root
		// Assignment id as task_id (AssistantRootLink).
		if a, rootErr := b.RootAssignmentByID(ctx, id); rootErr == nil {
			return b.assistantCloseRoot(ctx, actor, current, a)
		}
	}
	if err != nil {
		return pa.WorkLink{}, err
	}
	if !ownsAssistantCancel(r.AssistantOwner, actor) {
		return pa.WorkLink{}, assistantFailure(pa.ScopeDenied, "work_owner")
	}
	if round == 0 {
		switch {
		case r.Result != nil && r.State.Terminal():
			round = r.Result.ReportRound
		case r.AssistantReview != nil:
			round = r.AssistantReview.Round
		}
	}
	closed := func(r Record) bool {
		return r.State.Terminal() && r.Result != nil && r.Result.ReportRound == round &&
			(r.AssistantReview != nil && r.AssistantReview.EndReason == assistantReviewClosed || r.canAmendWorkClose())
	}
	if closed(r) {
		return b.tryCloseSettledBotChild(ctx, r)
	}
	if r.State.Terminal() || r.assistantReviewExpired(b.now()) {
		return pa.WorkLink{}, assistantFailure(pa.Expired, "work_finished")
	}
	if r.AssistantReview == nil || !r.awaitingDispatcher() {
		return pa.WorkLink{}, assistantFailure(pa.WorkStillExecuting, "work_still_executing")
	}
	if r.AssistantReview.Round != round {
		return pa.WorkLink{}, errAssistantReviewChanged
	}
	if r.AssistantReview.Pending != "" && !r.AssistantReview.DeliveryUnknown {
		return pa.WorkLink{}, assistantFailure(pa.WorkStillExecuting, "work_still_executing")
	}
	if err := b.recheckAssistantTurn(ctx, actor); err != nil {
		return pa.WorkLink{}, err
	}
	settled, ids, err := b.settleGuarded(ctx, id, SettleState(r.Result.Status), "", nil, func(rec *Record) error {
		if rec.assistantReviewExpired(b.now()) {
			return assistantFailure(pa.Expired, "work_finished")
		}
		if !rec.awaitingDispatcher() {
			return assistantFailure(pa.WorkStillExecuting, "work_still_executing")
		}
		if rec.AssistantReview.Round != round {
			return errAssistantReviewChanged
		}
		if rec.AssistantReview.Pending != "" && !rec.AssistantReview.DeliveryUnknown {
			return assistantFailure(pa.WorkStillExecuting, "work_still_executing")
		}
		rec.AssistantReview.EndReason = assistantReviewClosed
		return nil
	})
	if errors.Is(err, errAlreadyTerminal) {
		if closed(settled) {
			return b.tryCloseSettledBotChild(ctx, settled)
		}
		return pa.WorkLink{}, assistantFailure(pa.Expired, "work_finished")
	}
	if err != nil {
		return pa.WorkLink{}, err
	}
	b.runRecorded(ctx, ids)
	return b.tryCloseSettledBotChild(ctx, settled)
}

// AssistantCancelWork stops a live Bot-dispatched child task (or Bot-opened
// Root), preserves any branch commits as a pending landing, releases claims,
// closes the worker's terminal or owned ACP session, and is idempotent on
// repeat cancellation by the same owning Bot.
func (b *Broker) AssistantCancelWork(ctx context.Context, actor pa.AssistantExecutionActor, id, reason, key string) (pa.WorkLink, error) {
	current, err := b.assistantAuthority().verify(ctx, actor, pa.DispatchWork)
	if err != nil {
		return pa.WorkLink{}, err
	}
	ctx, done := actor.WorkContext(ctx)
	defer done()
	if !IsTaskID(id) {
		return pa.WorkLink{}, assistantFailure(pa.Invalid, "task_id")
	}
	reason = strings.Join(strings.Fields(reason), " ")
	if reason == "" || len(reason) > CancelReasonLimit {
		return pa.WorkLink{}, assistantFailure(pa.Invalid, "cancel_reason")
	}
	key = strings.TrimSpace(key)
	if len(key) > cancelKeyLimit {
		return pa.WorkLink{}, assistantFailure(pa.Invalid, "idempotency_key")
	}
	r, _, err := b.Record(ctx, id)
	if isNotFound(err) {
		if a, rootErr := b.RootAssignmentByID(ctx, id); rootErr == nil {
			return b.assistantCancelRoot(ctx, actor, current, a, reason)
		}
	}
	if err != nil {
		return pa.WorkLink{}, err
	}
	if !ownsAssistantCancel(r.AssistantOwner, actor) {
		return pa.WorkLink{}, assistantFailure(pa.ScopeDenied, "work_owner")
	}
	if r.Gate != nil || r.Kind == TaskKindVerificationGate {
		return pa.WorkLink{}, assistantFailure(pa.ScopeDenied, "gate_task_not_cancellable")
	}
	by := botCancelBy(actor.Fence.Key)
	if r.State.Terminal() {
		if isBotCancelledReplay(r, by, key) {
			return AssistantWorkSnapshotOf(r).Link, nil
		}
		return pa.WorkLink{}, assistantFailure(pa.Expired, "work_finished")
	}
	if err := b.recheckAssistantTurn(ctx, actor); err != nil {
		return pa.WorkLink{}, err
	}
	who := strings.TrimSpace(current.BotName)
	if who == "" {
		who = "its Bot"
	} else {
		who = "Bot " + who
	}
	verdict := "Cancelled by " + who + ": " + reason
	var stop []store.Effect
	if r.Callback != nil {
		stop = []store.Effect{callbackStopEffect(r)}
	} else {
		stopped, stopErr := b.stopChildBeforeCancel(ctx, r)
		if stopErr != nil {
			// Stop was not confirmed: keep the task live and its claims intact.
			return pa.WorkLink{}, assistantFailure(pa.OutcomeUnknown, "work_cancel_stop_unconfirmed")
		}
		if !stopped {
			stop = b.closeChild(r, r.ChildTerminalID != "")
		}
	}
	settled, ids, err := b.settleWith(ctx, id, StateCancelled, verdict, nil, func(rec *Record) {
		rec.Cancellation = &Cancellation{By: by, Key: key}
		if rec.AssistantReview != nil {
			rec.AssistantReview.EndReason = assistantReviewCancelled
			rec.AssistantReview.Pending = ""
		}
	}, stop...)
	if errors.Is(err, errAlreadyTerminal) {
		now, _, rerr := b.Record(ctx, id)
		if rerr != nil {
			return pa.WorkLink{}, rerr
		}
		if isBotCancelledReplay(now, by, key) {
			return AssistantWorkSnapshotOf(now).Link, nil
		}
		return pa.WorkLink{}, assistantFailure(pa.Expired, "work_finished")
	}
	if err != nil {
		return pa.WorkLink{}, err
	}
	b.runRecorded(ctx, ids)
	return AssistantWorkSnapshotOf(settled).Link, nil
}

func botCancelBy(key pa.BotKey) string {
	return "bot:" + key.BotID
}

func isBotCancelledReplay(r Record, by, key string) bool {
	if r.State != StateCancelled || r.Cancellation == nil || r.Cancellation.By != by {
		return false
	}
	return key == "" || r.Cancellation.Key == "" || r.Cancellation.Key == key
}

// tryCloseSettledBotChild checks whether a dispatcher-closed child is already
// landed or wrote nothing, and asks the audited closer to close its Session
// without waiting for the idle sweep. Unlanded or dirty worktrees remain open.
func (b *Broker) tryCloseSettledBotChild(ctx context.Context, r Record) (pa.WorkLink, error) {
	if !r.botWorker() || r.State != StateSuccess {
		return AssistantWorkSnapshotOf(r).Link, nil
	}
	if r.Landing != nil && r.Landing.State == LandingPending {
		b.DetectLandingsFor(ctx, []string{r.ID})
		if latest, _, err := b.Record(ctx, r.ID); err == nil {
			r = latest
		}
	}
	if r.Landing != nil && r.Landing.State == LandingPending &&
		b.Git != nil && r.Worktree != nil && !r.Worktree.Detached &&
		r.Worktree.Head != "" && r.Worktree.Base != "" && r.Worktree.Head != r.Worktree.Base {
		if deleted, code := b.proveChildBranch(ctx, r.Worktree, r.Worktree.Head); deleted && code == "" {
			if target, tcode := b.workAutoCloseTarget(ctx, r.Worktree.Repository); tcode == "" &&
				b.proveChildCheckoutOrRemoved(ctx, r.Worktree.Repository, r.Worktree.Path, target, r.Worktree.Head) == "" {
				if landed, err := b.land(ctx, r.ID, LandingRequest{
					State:   string(LandingLanded),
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
	if r.Landing != nil && r.Landing.State == LandingPending &&
		b.Git != nil && r.Worktree != nil &&
		r.Result != nil && r.Result.Status == "success" &&
		session.ReportCloseAllowsCheck(r.Result.CloseDecision()) &&
		b.nothingToLandRefusal(ctx, r) == "" {
		if landed, err := b.land(ctx, r.ID, LandingRequest{
			State:   string(LandingNothingToLand),
			Note:    "dispatcher closed without repository changes",
			Machine: true,
		}); err == nil {
			r = landed
		}
	}
	link := AssistantWorkSnapshotOf(r).Link
	closeBotChild := b.closeBotChildFn()
	if closeBotChild == nil || r.ChildTerminalID == "" || r.ChildConversationID == "" {
		return link, nil
	}
	if !workAutoCloseChildSettledLanding(r) {
		field := "work_landing_pending"
		if r.Worktree != nil && b.Git != nil {
			if target, code := b.workAutoCloseTarget(ctx, r.Worktree.Repository); code == "" {
				if code := b.proveCleanTargetCheckout(ctx, r.Worktree.Repository, r.Worktree.Path, target, ""); code != "" {
					field = code
				}
			}
		}
		return link, assistantFailure(pa.ReadOnly, field)
	}
	if code := b.ProveWorkAutoCloseChild(ctx, r); code != "" {
		return link, assistantFailure(pa.ReadOnly, code)
	}
	if err := closeBotChild(ctx, r); err != nil {
		var refusal *BotRootCloseRefusal
		if errors.As(err, &refusal) && refusal.Code == "close_scheduled" {
			link.CloseScheduled = true
			return link, nil
		}
		if errors.As(err, &refusal) && refusal.Field != "" {
			return link, assistantFailure(pa.ReadOnly, refusal.Field)
		}
		return link, err
	}
	if r.ChildCloseScheduled() {
		if err := b.ClearBotChildClose(context.WithoutCancel(ctx), r.ID, r.CloseRequestedFor); err != nil {
			return link, assistantFailure(pa.OutcomeUnknown, "work_close_unconfirmed")
		}
		link.CloseScheduled = false
	}

	return link, nil
}

func assistantWorkerGone(rd reading, r Record) bool {
	s, present := rd.session(r.ChildTerminalID)
	return r.ChildConversationID != "" && (present && s.IsAssistant() && s.ConversationID != "" && !sameAssistantWorkSession(r, s) ||
		(!present || !s.IsAssistant()) && rd.sourceComplete(r.ChildBackend))
}

// tendAssistantReview uses only conclusive observations to close a lost
// worker. A restart or an incomplete terminal inventory proves nothing.
func (b *Broker) tendAssistantReview(ctx context.Context, rd reading, r Record) (bool, bool) {
	if r.AssistantReview == nil {
		return false, false
	}
	expired := r.assistantReviewExpired(b.now())
	gone := assistantWorkerGone(rd, r)
	if !expired && !gone {
		return false, false
	}
	state, reason, why := StateFailure, assistantReviewSessionEnded, "The work Session ended before the dispatcher closed the task. / 工作 Session 在派工者關閉任務前已結束。"
	if expired {
		state, reason, why = StateTimeout, assistantReviewTimeout, "The dispatcher review window expired. / 派工者的覆核期限已到。"
	}
	if r.awaitingDispatcher() && r.AssistantReview.Pending == "" {
		state, why = SettleState(r.Result.Status), ""
	}
	_, ids, err := b.settleGuarded(ctx, r.ID, state, why, nil, func(current *Record) error {
		if current.AssistantReview.Round != r.AssistantReview.Round ||
			current.AssistantReview.Pending != r.AssistantReview.Pending ||
			current.awaitingDispatcher() != r.awaitingDispatcher() ||
			current.ChildConversationID != r.ChildConversationID || current.ChildTerminalID != r.ChildTerminalID ||
			expired && !current.assistantReviewExpired(b.now()) {
			return errAssistantReviewChanged
		}
		current.AssistantReview.EndReason = reason
		return nil
	})
	if err != nil {
		logWorkerPreservationFailure(r.ID, err)
		// This feature owns its deadlines even when this attempt loses a race.
		return true, false
	}
	b.runRecorded(ctx, ids)
	return true, expired
}

var errAssistantReviewChanged = assistantFailure(pa.ContextStale, "work_report_round")
