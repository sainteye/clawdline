package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	requestreceipt "github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// MaxBotViewingSeconds is how long one "I am looking at this chat" report from
// a console counts. The console repeats it well inside this while the chat is
// on screen and in focus, and says so at once when it stops.
const MaxBotViewingSeconds = 45

// MaxBotViewingHoldSeconds is the longest a decision push waits because the
// person seems to be looking at its chat. Past it the push goes anyway, so a
// screen left open on a desk delays the notification, never loses it.
const MaxBotViewingHoldSeconds = 300

// MaxBotViewingChats is how many chats this daemon remembers as being looked at.
// A report past it is ignored: the push is sent, never held.
const MaxBotViewingChats = 256

// MaxBotDecisionPushRunes is how much of a Bot's question reaches a lock
// screen. The card in the chat holds the whole question.
const MaxBotDecisionPushRunes = 120

// BotPresence retains the registered console viewing policy at the Broker API.
type BotPresence struct {
	memory botsvc.BotPresence
}

func (p *BotPresence) Report(bot, conversation string, viewing bool, at time.Time) {
	if p != nil {
		p.memory.Report(bot, conversation, viewing, at, MaxBotViewingChats, MaxBotViewingSeconds*time.Second)
	}
}

func (p *BotPresence) Viewing(bot, conversation string, at time.Time) bool {
	return p != nil && p.memory.Viewing(bot, conversation, at, MaxBotViewingSeconds*time.Second)
}

func (p *BotPresence) Count() int {
	if p == nil {
		return 0
	}
	return p.memory.Count()
}

func BotDecisionSummary(question string) string {
	return botsvc.BotDecisionSummary(question, MaxBotDecisionPushRunes)
}

func (b *Broker) botWorkDelivery(ctx context.Context, id string) (botsvc.WorkDelivery, error) {
	r, _, err := b.Ledger.Record(ctx, id)
	if err != nil {
		return botsvc.WorkDelivery{}, err
	}
	d := botsvc.WorkDelivery{
		Owner: r.AssistantOwner, Review: r.AssistantReview, State: r.State, AwaitingReview: r.AwaitingDispatcher(),
		FinishedAt: r.FinishedAt, AwaitingDialogSince: r.AwaitingDialogSince,
		Snapshot: func() botsvc.AssistantWorkSnapshot { return AssistantWorkSnapshotOf(r) },
	}
	if r.Result != nil {
		d.ReportRound = r.Result.ReportRound
	}
	if r.Cancellation != nil {
		d.CancelledBy = r.Cancellation.By
	}
	if r.Landing != nil {
		d.LandingState, d.LandingAt = r.Landing.State, r.Landing.At
	}
	return d, nil
}

func (b *Broker) LaunchAcceptedRoot(ctx context.Context, a model.RootAssignment, req brokerstate.RootAssignmentRequest, dir string) {
	launch, cancel := outboxsvc.EffectContext(ctx)
	go func() {
		defer cancel()
		b.Coordination.FinishRootAssignment(launch, a, req, dir)
		if rootChanged := b.Bots.RootChangedSink(); rootChanged != nil {
			outcome, done := outboxsvc.RecordContext(launch)
			defer done()
			if err := rootChanged(outcome, a.ID); err != nil {
				log.Printf("broker: Bot Root %s opening projection pending: %v", a.ID, err)
			}
		}
	}()
}

// ParentRootAssignment associates a child dispatch with the Root executor
// already resolved for admission. Missing provenance leaves the link unknown.
func (b *Broker) ParentRootAssignment(ctx context.Context, row session.Session) string {
	if b.Ledger.Store == nil || b.Ledger.Store.Handovers == nil || row.ID == "" {
		return ""
	}
	roots, err := botsvc.RootAssignmentsForTerminals(ctx, b.Ledger.Store.Handovers, []string{row.ID})
	if err != nil {
		return ""
	}
	var match string
	for _, root := range roots {
		if root.Closure == nil && root.BotOwner != nil && botsvc.RootExecutorMatchesWithProcessStart(root, row, b.Host.ProcessStartTime) {
			if match != "" {
				return ""
			}
			match = root.ID
		}
	}
	return match
}

func rootAssistantOwner(owner *model.RootBotOwner) *model.AssistantOwner {
	return botsvc.RootAssistantOwner(owner)
}

func ownsAssistantCancel(owner *model.AssistantOwner, actor pa.AssistantExecutionActor) bool {
	return botsvc.OwnsCancel(owner, actor)
}

var errRootOpenerUnknown = botsvc.ErrRootOpenerUnknown

// ResolveRootOpener repairs pre-existing peer Roots using the dispatch
// command's receipt. New admissions already carry the actor's fence and turn.
func (b *Broker) ResolveRootOpener(ctx context.Context, a model.RootAssignment) (model.RootAssignment, error) {
	owner := a.BotOwner
	if owner == nil || owner.Fence.Key == owner.Command.Key {
		return a, nil
	}
	legacyOpener := b.Bots.LegacyRootOpenerFn()
	if legacyOpener == nil {
		return a, errRootOpenerUnknown
	}
	turn, err := legacyOpener(botsvc.HostContext(ctx), *owner)
	if err != nil {
		return a, err
	}
	if turn.ID == "" || turn.Fence.Key != owner.Command.Key || turn.Fence.Project != owner.Fence.Project || turn.Fence.ConversationID == "" {
		return a, errRootOpenerUnknown
	}
	return b.Coordination.UpdateAssignment(ctx, a.ID, "root_assignment.opener_recovered", func(current *model.RootAssignment) {
		if current.BotOwner != nil && current.BotOwner.Fence == owner.Fence && current.BotOwner.Command == owner.Command {
			current.BotOwner.Fence, current.BotOwner.TurnID = turn.Fence, turn.ID
		}
	})
}

const eventWorkCloseRefused = botsvc.EventWorkCloseRefused

const effectWorkerReminder = botsvc.EffectWorkerReminder

func workerReminderView(r brokerstate.Record) botsvc.WorkerReminderView {
	return botsvc.WorkerReminderView{
		BotWorker: r.BotWorker(), State: r.State, AwaitingDialogSince: r.AwaitingDialogSince,
		AwaitingReview: r.AwaitingDispatcher(), Review: r.AssistantReview, ExpectedRound: r.WorkerExpectedRound(),
		Owner: r.AssistantOwner, Conversation: r.ChildConversationID,
	}
}

func workerReminderEligible(r brokerstate.Record, round int) bool {
	return botsvc.WorkerReminderEligible(workerReminderView(r), round)
}

// LiveBotChildren returns briefed Bot-owned child tasks currently eligible for
// proactive unreported-work observation, skipping tasks waiting on a callback.
func (b *Broker) LiveBotChildren(ctx context.Context) ([]brokerstate.Record, error) {
	live, err := b.Ledger.LiveTasks(ctx)
	if err != nil {
		return nil, err
	}
	waitingOnCallback := map[[2]string]bool{}
	for _, r := range live {
		if r.Callback != nil && r.Root != nil {
			waitingOnCallback[[2]string{r.Callback.CallingSessionID, r.Root.SessionID}] = true
		}
	}
	var out []brokerstate.Record
	for _, r := range live {
		if r.Callback != nil || !workerReminderEligible(r, r.WorkerExpectedRound()) {
			continue
		}
		if waitingOnCallback[[2]string{r.ChildTerminalID, r.ChildConversationID}] {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// RecordWorkerReminder reserves newly observed conditions for the task's active
// round and records its outbox effect atomically. Repeated observations in the
// same round never enqueue a second reminder for the same condition.
func (b *Broker) RecordWorkerReminder(ctx context.Context, d botsvc.WorkerReminder) error {
	if d.Conditions == 0 || d.Round < 1 {
		return nil
	}
	_, ids, err := b.Ledger.MutateTx(ctx, d.TaskID, "task.worker_reminded", func(_ ports.BrokerTaskTx, r *brokerstate.Record) ([]ledger.Effect, error) {
		if !workerReminderEligible(*r, d.Round) {
			return nil, brokerstate.ErrUnchanged
		}
		reminders, effect, err := botsvc.ReserveWorkerReminder(d, r.WorkerReminders)
		if err != nil {
			return nil, err
		}
		if reminders == nil {
			return nil, brokerstate.ErrUnchanged
		}
		r.WorkerReminders = reminders
		return []ledger.Effect{effect}, nil
	})
	if err != nil {
		if errors.Is(err, brokerstate.ErrUnchanged) {
			return nil
		}
		return err
	}
	b.RunRecorded(ctx, ids)
	return nil
}

// ObserveAssistantWorkSession reads the current live state and scrubbed recent
// output of a child task or Bot-opened Root owned by actor. It never mutates,
// resumes or wakes the target Session.
func (b *Broker) ObserveAssistantWorkSession(ctx context.Context, actor pa.AssistantExecutionActor, taskID string) (*pa.WorkSessionObservation, error) {
	if _, err := b.Bots.CurrentAssistantAuthority().Verify(ctx, actor, pa.ReadWork); err != nil {
		return nil, err
	}
	if !model.IsTaskID(taskID) {
		return nil, brokerstate.AssistantFailure(pa.Invalid, "task_id")
	}
	r, _, err := b.Ledger.Record(ctx, taskID)
	if err == nil {
		if !b.Bots.OwnsWork(ctx, r.AssistantOwner, actor) {
			return nil, brokerstate.AssistantFailure(pa.ScopeDenied, "work_owner")
		}
		return b.observeChildWorkSession(ctx, r), nil
	}
	if !model.IsNotFound(err) {
		return nil, err
	}
	a, rootErr := b.Coordination.RootAssignmentByID(ctx, taskID)
	if rootErr != nil {
		return nil, rootErr
	}
	if !b.Bots.OwnsWork(ctx, rootAssistantOwner(a.BotOwner), actor) {
		return nil, brokerstate.AssistantFailure(pa.ScopeDenied, "work_owner")
	}
	return botsvc.ObserveRootWorkSession(ctx, b.botSessionObservation(), a), nil
}

func (b *Broker) botSessionObservation() botsvc.SessionObservation {
	obs := botsvc.SessionObservation{ProcessStart: b.Host.ProcessStartTime, Now: b.Ledger.Now}
	if b.Host.Live != nil || b.Beat.Reading != nil {
		obs.Lookup = func(ctx context.Context, terminal, backend string) (session.Session, bool, bool) {
			rd := b.Beat.Read(ctx)
			s, ok := rd.Session(terminal)
			return s, ok, rd.SourceComplete(backend)
		}
	}
	if b.Host.Sessions != nil {
		obs.Tail = b.Host.Sessions.WorkSessionTail
	}
	return obs
}

func (b *Broker) observeChildWorkSession(ctx context.Context, r brokerstate.Record) *pa.WorkSessionObservation {
	input := botsvc.ChildObservation{State: r.State, AwaitingDialogSince: r.AwaitingDialogSince, Executor: brokerstate.BotChildExecutor(r)}
	if r.AssistantReview != nil {
		input.DeliveryUnknown = r.AssistantReview.DeliveryUnknown
		if !r.State.Terminal() {
			input.ExpectedReportRound = r.ExpectedReportRound()
		}
	}
	return botsvc.ObserveChildWorkSession(ctx, b.botSessionObservation(), input)
}

func (b *Broker) RootConversationMatches(ctx context.Context, a model.RootAssignment, conversationID string) bool {
	return botsvc.RootConversationMatches(ctx, b.botSessionObservation(), a, conversationID)
}

// AssistantMessageWork types a Bot's message into the composer of a work
// Session this Bot, or another Bot of its Project, dispatched and whose
// Session is still open. A finished task's open Session is resumed by it.
func (b *Broker) AssistantMessageWork(ctx context.Context, actor pa.AssistantExecutionActor, taskID, text, key string) (outboxsvc.Relayed, error) {
	current, err := b.Bots.CurrentAssistantAuthority().Verify(ctx, actor, pa.DispatchWork)
	if err != nil {
		return outboxsvc.Relayed{}, err
	}
	ctx, done := actor.WorkContext(ctx)
	defer done()
	key, err = botsvc.ValidateMessageRequest(taskID, text, key)
	if err != nil {
		return outboxsvc.Relayed{}, err
	}
	r, _, err := b.Ledger.Record(ctx, taskID)
	owner := r.AssistantOwner
	var root model.RootAssignment
	if model.IsNotFound(err) {
		root, err = b.Coordination.RootAssignmentByID(ctx, taskID)
		owner = rootAssistantOwner(root.BotOwner)
	}
	if err != nil {
		return outboxsvc.Relayed{}, err
	}
	if !b.Bots.OwnsWork(ctx, owner, actor) {
		return outboxsvc.Relayed{}, brokerstate.AssistantFailure(pa.ScopeDenied, "work_owner")
	}

	receipt, digest := botsvc.WorkMessageReceipt(outboxsvc.ScopeMessages, owner.Fence, taskID, text, key)
	claim, err := b.Ledger.Store.Receipts.ClaimReceipt(ctx, receipt, digest, requestreceipt.Policy{}, b.Ledger.Now())
	if err != nil {
		return outboxsvc.Relayed{}, model.StoreError(err)
	}
	if answered, err, done := outboxsvc.Claimed(ctx, b.Ledger.Store.Receipts, receipt, claim); done {
		return answered, err
	}
	recorded := false
	defer func() {
		if !recorded {
			_ = b.Ledger.Store.Receipts.ReleaseReceipt(context.WithoutCancel(ctx), receipt)
		}
	}()

	var target session.Session
	var review *brokerstate.Record
	var message outboxsvc.MessageEffect
	if root.ID != "" {
		if root.Closure != nil || root.State == model.AssignmentFailed {
			return outboxsvc.Relayed{}, brokerstate.AssistantFailure(pa.Expired, "work_finished")
		}
		if root.State != model.AssignmentBriefed || root.Executor == nil {
			return outboxsvc.Relayed{}, brokerstate.AssistantFailure(pa.Offline, "work_not_running")
		}
		target, _ = b.Beat.Read(ctx).Session(root.Executor.TerminalID)
		var matchRoot func(model.RootAssignment, session.Session) bool
		if b.Host.Sessions != nil {
			matchRoot = b.Host.Sessions.MatchRootWorkProcess
		}
		if !botsvc.SameRootWorkSession(root, target, matchRoot) {
			return outboxsvc.Relayed{}, brokerstate.AssistantFailure(pa.Offline, "work_session")
		}
		message.WorkRoot, message.WorkConversation = root.ID, target.ConversationID
	} else {
		target, err = b.assistantChildMessageTarget(ctx, &r)
		if err != nil {
			return outboxsvc.Relayed{}, err
		}
		if r.AssistantReview != nil && !r.State.Terminal() {
			review = &r
		} else if r.State.Terminal() {
			message.WorkTask, message.WorkFinished = r.ID, true
		}
	}
	if b.Host.IsChoosing(ctx, target.ID) {
		return outboxsvc.Relayed{}, brokerstate.AssistantFailure(pa.CapacityFull, "work_session_menu")
	}
	sender := botsvc.WorkMessageSender(current.BotAgent, owner.BotName, target, taskID)
	source := messageSource{ID: sender.ID, Assistant: sender.Assistant, Label: sender.Label}
	body := botsvc.AssistantWorkMessageBody(sender.Name, text)
	if review != nil {
		round := r.AssistantReview.Round
		if r.AwaitingDispatcher() {
			if round > pa.MaxWorkContinuations {
				return outboxsvc.Relayed{}, brokerstate.AssistantFailure(pa.CapacityFull, "work_continuations")
			}
			workChanged := b.Bots.WorkChangedSink()
			if workChanged == nil {
				return outboxsvc.Relayed{}, brokerstate.AssistantFailure(pa.Offline, "work_result_sink")
			}
			if err := workChanged(botsvc.HostContext(ctx), AssistantWorkSnapshotOf(r)); err != nil {
				return outboxsvc.Relayed{}, pa.NotSent(err, "work_result_sink")
			}
			round++
		}
		body = b.assistantRoundInstruction(r, round) + "\n\n" + body
	}
	if r.CanAmendWorkClose() {
		revision := r.WorkInputRevision
		message.ExpectedWorkInputRevision = &revision
		command := fmt.Sprintf("clawdline session report --task-dir %q --close-revision %d --summary %q --close ready", b.Ledger.Resources.Tasks.Path(r.ID), revision+1, "Ready to close.")
		body = "To amend only this finished task's close decision, use the task credential with:\n" + command +
			"\nUse --close keep with --close-reason to keep it open. / 只更正已完成任務的關閉決策時，請用上述指令。若要保留，改用 --close keep 並附 --close-reason。\n\n" + body
	}
	if err := b.Bots.RecheckTurn(ctx, actor); err != nil {
		return outboxsvc.Relayed{}, err
	}
	message.Source, message.Target = source.ID, target.ID
	answer, durable, err := b.typeMessage(ctx, receipt, source, message, body, review)
	recorded = durable
	return answer, err
}

func (b *Broker) assistantChildMessageTarget(ctx context.Context, r *brokerstate.Record) (session.Session, error) {
	finished := r.State.Terminal()
	if !finished && (r.State != model.StateBriefed || r.ChildTerminalID == "") {
		return session.Session{}, brokerstate.AssistantFailure(pa.Offline, "work_not_running")
	}
	rd := b.Beat.Read(ctx)
	target, ok := rd.Session(r.ChildTerminalID)
	if finished {
		if !ok || !brokerstate.SameAssistantWorkSession(*r, target) {
			return session.Session{}, brokerstate.AssistantFailure(pa.Expired, "work_finished")
		}
		closing, err := b.Ledger.Store.Outbox.Effects(ctx, brokerstate.EffectCloseChild, r.ID)
		if err != nil {
			return session.Session{}, model.StoreError(err)
		}
		if len(closing) != 0 {
			return session.Session{}, brokerstate.AssistantFailure(pa.Expired, "work_finished")
		}
	}
	if r.AssistantReview != nil && !finished {
		if r.AssistantReviewExpired(b.Ledger.Now()) || assistantWorkerGone(rd, *r) {
			return session.Session{}, brokerstate.AssistantFailure(pa.Expired, "work_finished")
		}
		*r = b.Dispatch.NoteChildConversation(ctx, rd, *r)
		if !brokerstate.SameAssistantWorkSession(*r, target) {
			return session.Session{}, brokerstate.AssistantFailure(pa.Offline, "work_session")
		}
	}
	if !ok || !target.IsAssistant() {
		return session.Session{}, brokerstate.AssistantFailure(pa.Offline, "work_session")
	}
	return target, nil
}
