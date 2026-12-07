package orchestrator

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	requestreceipt "github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

var (
	ErrAssistantBridgeUnavailable = botsvc.ErrAssistantBridgeUnavailable
	ErrBotHostUnavailable         = botsvc.ErrBotHostUnavailable
	ErrAssistantHostOwned         = botsvc.ErrAssistantHostOwned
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

func NewAssistantAuthority(o brokerstate.AssistantAuthorityOptions) (*brokerstate.AssistantAuthority, error) {
	return botsvc.NewAssistantAuthority(o)
}

func AssistantTaskID(command pa.Command) string { return botsvc.AssistantTaskID(command) }

func AssistantRequestHash(q pa.WorkRequest) string { return botsvc.AssistantRequestHash(q) }

func (b *Broker) AttachAssistantHost(authority *brokerstate.AssistantAuthority, bridge brokerstate.AssistantBridge, discovery func(context.Context, work.DiscoveryHandoff) (string, error)) error {
	return b.Bots.AttachAssistantHost(authority, bridge, discovery)
}

func (b *Broker) SetAssistantBridge(bridge brokerstate.AssistantBridge) {
	b.Bots.SetAssistantBridge(bridge)
}

func (b *Broker) ResetAssistantHost() { b.Bots.ResetAssistantHost() }

func (b *Broker) botService() *brokerstate.BotService {
	if b == nil {
		return nil
	}
	return b.Bots
}

func (b *Broker) CurrentAssistantAuthority() *brokerstate.AssistantAuthority {
	return b.assistantAuthority()
}

func (b *Broker) CurrentAssistantBridge() brokerstate.AssistantBridge {
	return b.botService().CurrentAssistantBridge()
}

func (b *Broker) assistantAuthority() *brokerstate.AssistantAuthority {
	return b.botService().CurrentAssistantAuthority()
}

func (b *Broker) AttachBotPermission(fn func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error)) {
	b.Bots.AttachBotPermission(fn)
}

func (b *Broker) workChangedSink() func(context.Context, brokerstate.AssistantWorkSnapshot) error {
	return b.botService().WorkChangedSink()
}

func (b *Broker) workCompletedSink() func(context.Context, brokerstate.AssistantWorkSnapshot) error {
	return b.botService().WorkCompletedSink()
}

func (b *Broker) workCloseBlockedSink() func(context.Context, brokerstate.WorkCloseBlocked) error {
	return b.botService().WorkCloseBlockedSink()
}

func (b *Broker) workRemindedSink() func(context.Context, brokerstate.WorkerReminder, brokerstate.AssistantOwner) error {
	return b.botService().WorkRemindedSink()
}

func (b *Broker) RootChangedSink() func(context.Context, string) error {
	return b.botService().RootChangedSink()
}

func (b *Broker) RootDeliveredSink() func(context.Context, brokerstate.AssistantRootDelivery) error {
	return b.botService().RootDeliveredSink()
}

func (b *Broker) rootRemindedSink() func(context.Context, brokerstate.RootReminder, brokerstate.RootBotOwner) error {
	return b.botService().RootRemindedSink()
}

func (b *Broker) RootClosedSink() func(context.Context, brokerstate.AssistantRootClosure) error {
	return b.botService().RootClosedSink()
}

func (b *Broker) legacyRootOpenerFn() func(context.Context, brokerstate.RootBotOwner) (pa.Turn, error) {
	return b.botService().LegacyRootOpenerFn()
}

func (b *Broker) isPeerOriginTurn(ctx context.Context, bot pa.BotKey, turnID string) bool {
	return b.botService().IsPeerOriginTurn(ctx, bot, turnID)
}

func (b *Broker) botAgentFn() func(context.Context, string) (brokerstate.BotCaller, bool) {
	return b.botService().BotAgentFn()
}

func (b *Broker) BotAgent(ctx context.Context, conversationID string) (brokerstate.BotCaller, bool) {
	return b.botService().BotAgent(ctx, conversationID)
}

func (b *Broker) closeBotRootFn() func(context.Context, brokerstate.RootAssignment) error {
	return b.botService().CloseBotRootFn()
}

func (b *Broker) CancelBotRootFn() func(context.Context, brokerstate.RootAssignment, string) error {
	return b.botService().CancelBotRootFn()
}

func (b *Broker) closeBotChildFn() func(context.Context, brokerstate.Record) error {
	return b.botService().CloseBotChildFn()
}

const (
	EffectBotCompletedPush   = botsvc.EffectBotCompletedPush
	EffectBotDecisionPush    = botsvc.EffectBotDecisionPush
	EffectBotDecisionRetract = botsvc.EffectBotDecisionRetract
)

func BotMessageTag(machine, bot, message string) string {
	return botsvc.BotMessageTag(machine, bot, message)
}

func BotDecisionTag(machine, bot, permission string) string {
	return botsvc.BotDecisionTag(machine, bot, permission)
}

func BotDecisionSummary(question string) string {
	return botsvc.BotDecisionSummary(question, MaxBotDecisionPushRunes)
}

func (b *Broker) BotPersonMessageIntent(ctx context.Context, tx *sql.Tx, bot pa.Bot, msg pa.Message, reply bool) error {
	return botsvc.BotPersonMessageIntent(ctx, b.Store, tx, bot, msg, reply, MaxBotDecisionPushRunes)
}

func (b *Broker) BotDecisionIntent(ctx context.Context, tx *sql.Tx, bot pa.Bot, conversation string, offer pa.PermissionOffer) error {
	return botsvc.BotDecisionIntent(ctx, b.Store, tx, bot, conversation, offer, MaxBotDecisionPushRunes)
}

func (b *Broker) botPushDelivery() botsvc.PushDelivery {
	return botsvc.PushDelivery{Port: b.Outbox.Notifications, Language: b.botNotificationLanguage}
}

func runBotCompletedPush(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	return botsvc.RunBotCompletedPush(ctx, b.botPushDelivery(), e)
}

func runBotDecisionPush(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	return b.Bots.RunBotDecisionPush(ctx, b.botPushDelivery(), e, b.Now)
}

func runBotDecisionRetract(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	return botsvc.RunBotDecisionRetract(ctx, b.botPushDelivery(), b.Store, e)
}

func (b *Broker) holdBotDecisionPush(e ledger.Effect) bool {
	return b.Bots.HoldBotDecisionPush(e, b.Now, MaxBotViewingHoldSeconds*time.Second)
}

func init() {
	effectHandlers[work.DiscoveryHandoffEffect] = effectHandler{idempotent: true, run: runDiscoveryHandoff}
	effectHandlers[brokerstate.EffectAssistantWorkCompleted] = effectHandler{idempotent: true, run: runAssistantWorkCompleted}
	effectHandlers[brokerstate.EffectAssistantWorkWaiting] = effectHandler{idempotent: true, run: runAssistantWorkWaiting}
	effectHandlers[brokerstate.EffectAssistantWorkLanding] = effectHandler{idempotent: true, run: runAssistantWorkLanding}
}

func runDiscoveryHandoff(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	return botsvc.RunDiscoveryHandoff(ctx, b.Bots, e, b.Now)
}

func runAssistantWorkCompleted(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	return botsvc.RunAssistantWorkCompleted(ctx, b.Bots, e, b.botWorkDelivery, b.Now)
}

func runAssistantWorkLanding(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	return botsvc.RunAssistantWorkLanding(ctx, b.Bots, e, b.botWorkDelivery, b.Now)
}

func runAssistantWorkWaiting(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	return botsvc.RunAssistantWorkWaiting(ctx, b.Bots, e, b.botWorkDelivery, b.Now)
}

func (b *Broker) botWorkDelivery(ctx context.Context, id string) (botsvc.WorkDelivery, error) {
	r, _, err := b.Record(ctx, id)
	if err != nil {
		return botsvc.WorkDelivery{}, err
	}
	d := botsvc.WorkDelivery{
		Owner: r.AssistantOwner, Review: r.AssistantReview, State: r.State, AwaitingReview: r.AwaitingDispatcher(),
		FinishedAt: r.FinishedAt, AwaitingDialogSince: r.AwaitingDialogSince,
		Snapshot: func() brokerstate.AssistantWorkSnapshot { return AssistantWorkSnapshotOf(r) },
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

func AssistantWorkGivenUp(s brokerstate.AssistantWorkSnapshot, code pa.ErrorCode) bool {
	return botsvc.AssistantWorkGivenUp(s, code)
}

func AssistantRootLink(a brokerstate.RootAssignment) pa.WorkLink { return botsvc.AssistantRootLink(a) }

func RootDeliveryLink(link pa.WorkLink, id string, close session.ReportClose, files ...session.ReportFile) pa.WorkLink {
	return botsvc.RootDeliveryLink(link, id, close, files...)
}

func workReportFilesMeta(files []session.ReportFile) []pa.WorkReportFile {
	return botsvc.WorkReportFilesMeta(files)
}

func (b *Broker) RootAssignmentsForTerminals(ctx context.Context, terminals []string) ([]brokerstate.RootAssignment, error) {
	return botsvc.RootAssignmentsForTerminals(ctx, b.Store, terminals)
}

func (b *Broker) recordSessionDelivery(ctx context.Context, row session.Session, delivery brokerstate.RootDeliveryPayload, reportFiles []session.ReportFile, event ledger.Event, push ledger.Effect) error {
	return botsvc.RecordSessionDelivery(ctx, b.Store, b.ReportFilesRoot(), func(ctx context.Context, ids []int64) { b.RunRecorded(ctx, ids) }, row, delivery, reportFiles, event, push)
}

func RootExecutorMatchesWithProcessStart(a brokerstate.RootAssignment, row session.Session, processStart func(int) time.Time) bool {
	return botsvc.RootExecutorMatchesWithProcessStart(a, row, processStart)
}

func (b *Broker) LaunchAcceptedRoot(ctx context.Context, a brokerstate.RootAssignment, req brokerstate.RootAssignmentRequest, dir string) {
	launch, cancel := brokerstate.EffectContext(ctx)
	go func() {
		defer cancel()
		b.FinishRootAssignment(launch, a, req, dir)
		if rootChanged := b.RootChangedSink(); rootChanged != nil {
			outcome, done := brokerstate.RecordContext(launch)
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
	if b.Store == nil || row.ID == "" {
		return ""
	}
	roots, err := b.RootAssignmentsForTerminals(ctx, []string{row.ID})
	if err != nil {
		return ""
	}
	var match string
	for _, root := range roots {
		if root.Closure == nil && root.BotOwner != nil && b.RootExecutorMatches(root, row) {
			if match != "" {
				return ""
			}
			match = root.ID
		}
	}
	return match
}

// RootExecutorMatches restricts a terminal observation to the process that
// could have run the briefing, using the broker's ProcessPort when
// ExpectedStart was not already populated. A reused pane cannot inherit the
// assignment. Owned ACP terminal IDs are never reused; after a daemon restart
// they may rest with PID 0 or respawn with a newer process start.
func (b *Broker) RootExecutorMatches(a brokerstate.RootAssignment, row session.Session) bool {
	return RootExecutorMatchesWithProcessStart(a, row, b.ProcessStartTime)
}

func (b *Broker) ownsAssistantWork(ctx context.Context, owner *brokerstate.AssistantOwner, actor pa.AssistantExecutionActor) bool {
	return b.Bots.OwnsWork(ctx, owner, actor)
}

func rootAssistantOwner(owner *brokerstate.RootBotOwner) *brokerstate.AssistantOwner {
	return botsvc.RootAssistantOwner(owner)
}

func ownsAssistantCancel(owner *brokerstate.AssistantOwner, actor pa.AssistantExecutionActor) bool {
	return botsvc.OwnsCancel(owner, actor)
}

func (b *Broker) assistantCloseRoot(ctx context.Context, actor pa.AssistantExecutionActor, _ brokerstate.AssistantCurrent, a brokerstate.RootAssignment) (pa.WorkLink, error) {
	return botsvc.CloseRoot(ctx, b.Bots, botsvc.RootClosePorts{
		Read: b.RootAssignmentByID,
		RecordVanished: func(ctx context.Context, a brokerstate.RootAssignment) error {
			return b.RecordVanishedBotRoot(ctx, b.Read(ctx), a)
		},
		DeliveryPending: beatsvc.ErrRootDeliveryPending,
	}, actor, a)
}

func (b *Broker) assistantCancelRoot(ctx context.Context, actor pa.AssistantExecutionActor, _ brokerstate.AssistantCurrent, a brokerstate.RootAssignment, reason string) (pa.WorkLink, error) {
	return botsvc.CancelRoot(ctx, b.Bots, b.CancelRootAssignment, actor, a, reason)
}

// RequestBotRootClose pins a close to the delivered report and work-input revision.
func (b *Broker) RequestBotRootClose(ctx context.Context, a brokerstate.RootAssignment, reportID string) error {
	return botsvc.ChangeRootCloseRequest(ctx, b.Store, b.Now, a.ID, reportID, &a.BotOwner.WorkInputRevision)
}

func (b *Broker) ClearBotRootClose(ctx context.Context, id, reportID string) error {
	return botsvc.ChangeRootCloseRequest(ctx, b.Store, b.Now, id, reportID, nil)
}

type RootReminderConditions = model.RootReminderConditions

const (
	RootUnreportedIdle   = model.RootUnreportedIdle
	RootUnreportedStuck  = model.RootUnreportedStuck
	RootUnreportedLanded = model.RootUnreportedLanded
)

const effectRootReminder = botsvc.EffectRootReminder

func init() {
	effectHandlers[effectRootReminder] = effectHandler{idempotent: true, run: runRootReminder}
}

func RootHasReport(a brokerstate.RootAssignment, conversation string, event ledger.Event) bool {
	return botsvc.RootHasReport(a, conversation, event)
}

func (b *Broker) RecordRootReminder(ctx context.Context, d brokerstate.RootReminder) error {
	return botsvc.RecordRootReminder(ctx, b.Store, b.Now, d)
}

func runRootReminder(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	readers := botsvc.RootReminderReaders{Assignment: b.RootAssignmentByID, ResolveOpener: b.ResolveRootOpener, Events: b.Store.LatestEvents}
	return botsvc.RunRootReminder(ctx, b.Bots, readers, b.Now, e)
}

var errRootOpenerUnknown = botsvc.ErrRootOpenerUnknown

// ResolveRootOpener repairs pre-existing peer Roots using the dispatch
// command's receipt. New admissions already carry the actor's fence and turn.
func (b *Broker) ResolveRootOpener(ctx context.Context, a brokerstate.RootAssignment) (brokerstate.RootAssignment, error) {
	owner := a.BotOwner
	if owner == nil || owner.Fence.Key == owner.Command.Key {
		return a, nil
	}
	legacyOpener := b.legacyRootOpenerFn()
	if legacyOpener == nil {
		return a, errRootOpenerUnknown
	}
	turn, err := legacyOpener(brokerstate.HostContext(ctx), *owner)
	if err != nil {
		return a, err
	}
	if turn.ID == "" || turn.Fence.Key != owner.Command.Key || turn.Fence.Project != owner.Fence.Project || turn.Fence.ConversationID == "" {
		return a, errRootOpenerUnknown
	}
	return b.UpdateAssignment(ctx, a.ID, "root_assignment.opener_recovered", func(current *brokerstate.RootAssignment) {
		if current.BotOwner != nil && current.BotOwner.Fence == owner.Fence && current.BotOwner.Command == owner.Command {
			current.BotOwner.Fence, current.BotOwner.TurnID = turn.Fence, turn.ID
		}
	})
}

const effectWorkCloseBlocked = botsvc.EffectWorkCloseBlocked

const eventWorkCloseRefused = botsvc.EventWorkCloseRefused

func init() {
	effectHandlers[effectWorkCloseBlocked] = effectHandler{idempotent: true, run: runWorkCloseBlocked}
}

func (b *Broker) RecordWorkCloseBlocked(ctx context.Context, terminal, conversation, reportID, code string, link pa.WorkLink) error {
	return botsvc.RecordWorkCloseBlocked(ctx, b.Store, b.Now, terminal, conversation, reportID, code, link)
}

func runWorkCloseBlocked(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	return botsvc.RunWorkCloseBlocked(ctx, b.Bots, b.Now, e)
}

type WorkerReminderConditions = model.WorkerReminderConditions

const (
	WorkerUnreportedIdle            = model.WorkerUnreportedIdle
	WorkerUnreportedStuck           = model.WorkerUnreportedStuck
	WorkerUnreportedDeliveryUnknown = model.WorkerUnreportedDeliveryUnknown
	WorkerUnreportedEarlyIdle       = model.WorkerUnreportedEarlyIdle
)

const effectWorkerReminder = botsvc.EffectWorkerReminder

func init() {
	effectHandlers[effectWorkerReminder] = effectHandler{idempotent: true, run: runWorkerReminder}
}

// SameAssistantWorkSession reports whether s is the exact Session bound to r.
func SameAssistantWorkSession(r brokerstate.Record, s session.Session) bool {
	return brokerstate.SameAssistantWorkSession(r, s)
}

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
	live, err := b.LiveTasks(ctx)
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
func (b *Broker) RecordWorkerReminder(ctx context.Context, d brokerstate.WorkerReminder) error {
	if d.Conditions == 0 || d.Round < 1 {
		return nil
	}
	_, ids, err := b.MutateTx(ctx, d.TaskID, "task.worker_reminded", func(_ ports.BrokerTaskTx, r *brokerstate.Record) ([]ledger.Effect, error) {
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

func runWorkerReminder(ctx context.Context, b *Broker, e ledger.Effect) brokerstate.EffectResult {
	read := func(ctx context.Context, id string) (botsvc.WorkerReminderView, error) {
		r, _, err := b.Record(ctx, id)
		return workerReminderView(r), err
	}
	return botsvc.RunWorkerReminder(ctx, b.Bots, read, b.Now, e)
}

// ObserveAssistantWorkSession reads the current live state and scrubbed recent
// output of a child task or Bot-opened Root owned by actor. It never mutates,
// resumes or wakes the target Session.
func (b *Broker) ObserveAssistantWorkSession(ctx context.Context, actor pa.AssistantExecutionActor, taskID string) (*pa.WorkSessionObservation, error) {
	if _, err := b.assistantAuthority().Verify(ctx, actor, pa.ReadWork); err != nil {
		return nil, err
	}
	if !brokerstate.IsTaskID(taskID) {
		return nil, brokerstate.AssistantFailure(pa.Invalid, "task_id")
	}
	r, _, err := b.Record(ctx, taskID)
	if err == nil {
		if !b.ownsAssistantWork(ctx, r.AssistantOwner, actor) {
			return nil, brokerstate.AssistantFailure(pa.ScopeDenied, "work_owner")
		}
		return b.observeChildWorkSession(ctx, r), nil
	}
	if !brokerstate.IsNotFound(err) {
		return nil, err
	}
	a, rootErr := b.RootAssignmentByID(ctx, taskID)
	if rootErr != nil {
		return nil, rootErr
	}
	if !b.ownsAssistantWork(ctx, rootAssistantOwner(a.BotOwner), actor) {
		return nil, brokerstate.AssistantFailure(pa.ScopeDenied, "work_owner")
	}
	return b.observeRootWorkSession(ctx, a), nil
}

func (b *Broker) botSessionObservation() botsvc.SessionObservation {
	obs := botsvc.SessionObservation{ProcessStart: b.ProcessStartTime, Now: b.Now}
	if b.Live != nil || b.Reading != nil {
		obs.Lookup = func(ctx context.Context, terminal, backend string) (session.Session, bool, bool) {
			rd := b.Read(ctx)
			s, ok := rd.Session(terminal)
			return s, ok, rd.SourceComplete(backend)
		}
	}
	if b.Sessions != nil {
		obs.Tail = b.Sessions.WorkSessionTail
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

func (b *Broker) observeRootWorkSession(ctx context.Context, a brokerstate.RootAssignment) *pa.WorkSessionObservation {
	return botsvc.ObserveRootWorkSession(ctx, b.botSessionObservation(), a)
}

func (b *Broker) RootConversationMatches(ctx context.Context, a brokerstate.RootAssignment, conversationID string) bool {
	return botsvc.RootConversationMatches(ctx, b.botSessionObservation(), a, conversationID)
}

// AssistantMessageWork types a Bot's message into the composer of a work
// Session this Bot, or another Bot of its Project, dispatched and whose
// Session is still open. A finished task's open Session is resumed by it.
//
// The child task or Root Assignment supplies the owner, the
// target terminal and the label. The model supplies only the task id, the
// text and its idempotency key. Delivery is the same durable outbox effect
// `clawdline send` uses, so its stages, busy-target refusals and restart
// behaviour are that route's. The body is framed as quoted dispatcher
// content: it carries no human approval and widens nothing the worker may do.
func (b *Broker) AssistantMessageWork(ctx context.Context, actor pa.AssistantExecutionActor, taskID, text, key string) (brokerstate.Relayed, error) {
	current, err := b.assistantAuthority().Verify(ctx, actor, pa.DispatchWork)
	if err != nil {
		return brokerstate.Relayed{}, err
	}
	ctx, done := actor.WorkContext(ctx)
	defer done()
	key, err = botsvc.ValidateMessageRequest(taskID, text, key)
	if err != nil {
		return brokerstate.Relayed{}, err
	}
	r, _, err := b.Record(ctx, taskID)
	owner := r.AssistantOwner
	var root brokerstate.RootAssignment
	if brokerstate.IsNotFound(err) {
		root, err = b.RootAssignmentByID(ctx, taskID)
		owner = rootAssistantOwner(root.BotOwner)
	}
	if err != nil {
		return brokerstate.Relayed{}, err
	}
	if !b.ownsAssistantWork(ctx, owner, actor) {
		return brokerstate.Relayed{}, brokerstate.AssistantFailure(pa.ScopeDenied, "work_owner")
	}

	// The receipt belongs to the owning Bot conversation, so its keys never
	// collide with a terminal's `clawdline send` keys or another Bot's.
	receipt, digest := botsvc.WorkMessageReceipt(ScopeMessages, owner.Fence, taskID, text, key)
	claim, err := b.Store.ClaimReceipt(ctx, receipt, digest, requestreceipt.Policy{}, b.Now())
	if err != nil {
		return brokerstate.Relayed{}, brokerstate.StoreError(err)
	}
	// A replay answers from the receipt even after the task has ended, so an
	// uncertain first call can be resolved under its original key.
	if answered, err, done := b.Claimed(ctx, receipt, claim); done {
		return answered, err
	}
	recorded := false
	defer func() {
		if !recorded {
			_ = b.Store.ReleaseReceipt(context.WithoutCancel(ctx), receipt)
		}
	}()

	var target session.Session
	var review *brokerstate.Record
	var message brokerstate.MessageEffect
	if root.ID != "" {
		if root.Closure != nil || root.State == brokerstate.AssignmentFailed {
			return brokerstate.Relayed{}, brokerstate.AssistantFailure(pa.Expired, "work_finished")
		}
		if root.State != brokerstate.AssignmentBriefed || root.Executor == nil {
			return brokerstate.Relayed{}, brokerstate.AssistantFailure(pa.Offline, "work_not_running")
		}
		target, _ = b.Read(ctx).Session(root.Executor.TerminalID)
		if !b.sameAssistantRootWorkSession(root, target) {
			return brokerstate.Relayed{}, brokerstate.AssistantFailure(pa.Offline, "work_session")
		}
		message.WorkRoot, message.WorkConversation = root.ID, target.ConversationID
	} else {
		target, err = b.assistantChildMessageTarget(ctx, &r)
		if err != nil {
			return brokerstate.Relayed{}, err
		}
		if r.AssistantReview != nil && !r.State.Terminal() {
			review = &r
		} else if r.State.Terminal() {
			message.WorkTask, message.WorkFinished = r.ID, true
		}
	}
	if b.IsChoosing(ctx, target.ID) {
		return brokerstate.Relayed{}, brokerstate.AssistantFailure(pa.CapacityFull, "work_session_menu")
	}
	sender := botsvc.WorkMessageSender(current.BotAgent, owner.BotName, target, taskID)
	source := messageSource{ID: sender.ID, Assistant: sender.Assistant, Label: sender.Label}
	body := botsvc.AssistantWorkMessageBody(sender.Name, text)
	if review != nil {
		round := r.AssistantReview.Round
		if r.AwaitingDispatcher() {
			if round > pa.MaxWorkContinuations {
				return brokerstate.Relayed{}, brokerstate.AssistantFailure(pa.CapacityFull, "work_continuations")
			}
			// Keep the previous result in the Bot's chat before starting another round.
			workChanged := b.workChangedSink()
			if workChanged == nil {
				return brokerstate.Relayed{}, brokerstate.AssistantFailure(pa.Offline, "work_result_sink")
			}
			if err := workChanged(brokerstate.HostContext(ctx), AssistantWorkSnapshotOf(r)); err != nil {
				return brokerstate.Relayed{}, pa.NotSent(err, "work_result_sink")
			}
			round++
		}
		body = b.assistantRoundInstruction(r, round) + "\n\n" + body
	}
	if r.CanAmendWorkClose() {
		revision := r.WorkInputRevision
		message.ExpectedWorkInputRevision = &revision
		command := fmt.Sprintf("clawdline session report --task-dir %q --close-revision %d --summary %q --close ready", b.Resources.Tasks.Path(r.ID), revision+1, "Ready to close.")
		body = "To amend only this finished task's close decision, use the task credential with:\n" + command +
			"\nUse --close keep with --close-reason to keep it open. / 只更正已完成任務的關閉決策時，請用上述指令。若要保留，改用 --close keep 並附 --close-reason。\n\n" + body
	}
	if err := b.RecheckAssistantTurn(ctx, actor); err != nil {
		return brokerstate.Relayed{}, err
	}
	message.Source, message.Target = source.ID, target.ID
	answer, durable, err := b.typeMessage(ctx, receipt, source, message, body, review)
	recorded = durable
	return answer, err
}

func (b *Broker) assistantChildMessageTarget(ctx context.Context, r *brokerstate.Record) (session.Session, error) {
	finished := r.State.Terminal()
	if !finished && (r.State != brokerstate.StateBriefed || r.ChildTerminalID == "") {
		return session.Session{}, brokerstate.AssistantFailure(pa.Offline, "work_not_running")
	}
	rd := b.Read(ctx)
	target, ok := rd.Session(r.ChildTerminalID)
	if finished {
		if !ok || !brokerstate.SameAssistantWorkSession(*r, target) {
			return session.Session{}, brokerstate.AssistantFailure(pa.Expired, "work_finished")
		}
		closing, err := b.Store.Effects(ctx, brokerstate.EffectCloseChild, r.ID)
		if err != nil {
			return session.Session{}, brokerstate.StoreError(err)
		}
		if len(closing) != 0 {
			return session.Session{}, brokerstate.AssistantFailure(pa.Expired, "work_finished")
		}
	}
	if r.AssistantReview != nil && !finished {
		if r.AssistantReviewExpired(b.Now()) || assistantWorkerGone(rd, *r) {
			return session.Session{}, brokerstate.AssistantFailure(pa.Expired, "work_finished")
		}
		*r = b.NoteChildConversation(ctx, rd, *r)
		if !brokerstate.SameAssistantWorkSession(*r, target) {
			return session.Session{}, brokerstate.AssistantFailure(pa.Offline, "work_session")
		}
	}
	if !ok || !target.IsAssistant() {
		return session.Session{}, brokerstate.AssistantFailure(pa.Offline, "work_session")
	}
	return target, nil
}

const AssistantWorkMessageSourcePrefix = botsvc.AssistantWorkMessageSourcePrefix

func AssistantWorkMessageBody(botName, text string) string {
	return botsvc.AssistantWorkMessageBody(botName, text)
}

func (b *Broker) rootWorkProcessMatcher() func(brokerstate.RootAssignment, session.Session) bool {
	if b.Sessions == nil {
		return nil
	}
	return b.Sessions.MatchRootWorkProcess
}

func (b *Broker) sameAssistantRootWorkSession(root brokerstate.RootAssignment, target session.Session) bool {
	return botsvc.SameRootWorkSession(root, target, b.rootWorkProcessMatcher())
}

func (b *Broker) checkAssistantRootWorkMessage(ctx context.Context, m brokerstate.MessageEffect, target session.Session) *brokerstate.Refusal {
	root, err := b.RootAssignmentByID(ctx, m.WorkRoot)
	return botsvc.CheckRootWorkMessage(root, err, m.WorkConversation, target, b.rootWorkProcessMatcher())
}
