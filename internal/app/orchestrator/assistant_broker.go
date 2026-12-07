package orchestrator

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/ports"
	requestreceipt "github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// Bot host ports and delivery values retain their Broker-facing types.
type (
	AssistantCurrent          = botsvc.AssistantCurrent
	AssistantAuthority        = botsvc.AssistantAuthority
	AssistantAuthorityOptions = botsvc.AssistantAuthorityOptions
	AssistantBridge           = botsvc.AssistantBridge
	AssistantBridgeFuncs      = botsvc.AssistantBridgeFuncs
	BotLifecycleHost          = botsvc.BotLifecycleHost[Record]
	BotLifecycleHostFuncs     = botsvc.BotLifecycleHostFuncs[Record]
	BotCaller                 = botsvc.BotCaller
	AssistantWorkSnapshot     = botsvc.AssistantWorkSnapshot
	AssistantRootDelivery     = botsvc.AssistantRootDelivery
	AssistantRootClosure      = botsvc.AssistantRootClosure
	RootReminder              = botsvc.RootReminder
	WorkerReminder            = botsvc.WorkerReminder
	WorkCloseBlocked          = botsvc.WorkCloseBlocked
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

func NewAssistantAuthority(o AssistantAuthorityOptions) (*AssistantAuthority, error) {
	return botsvc.NewAssistantAuthority(o)
}

func AssistantTaskID(command pa.Command) string { return botsvc.AssistantTaskID(command) }

func AssistantRequestHash(q pa.WorkRequest) string { return botsvc.AssistantRequestHash(q) }

func assistantFailure(code pa.ErrorCode, field string) error {
	return &pa.Failure{Code: code, Field: field}
}

func (b *Broker) AttachAssistantHost(authority *AssistantAuthority, bridge AssistantBridge, discovery func(context.Context, work.DiscoveryHandoff) (string, error)) error {
	return b.Bots.AttachAssistantHost(authority, bridge, discovery)
}

func (b *Broker) SetAssistantBridge(bridge AssistantBridge) { b.Bots.SetAssistantBridge(bridge) }
func (b *Broker) ResetAssistantHost()                       { b.Bots.ResetAssistantHost() }

func (b *Broker) botService() *BotService {
	if b == nil {
		return nil
	}
	return &b.Bots
}

func (b *Broker) CurrentAssistantAuthority() *AssistantAuthority { return b.assistantAuthority() }

func (b *Broker) CurrentAssistantBridge() AssistantBridge {
	return b.botService().CurrentAssistantBridge()
}

func (b *Broker) assistantAuthority() *AssistantAuthority {
	return b.botService().CurrentAssistantAuthority()
}

func (b *Broker) AttachBotPermission(fn func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error)) {
	b.Bots.AttachBotPermission(fn)
}

func (b *Broker) workChangedSink() func(context.Context, AssistantWorkSnapshot) error {
	return b.botService().WorkChangedSink()
}

func (b *Broker) workCompletedSink() func(context.Context, AssistantWorkSnapshot) error {
	return b.botService().WorkCompletedSink()
}

func (b *Broker) workCloseBlockedSink() func(context.Context, WorkCloseBlocked) error {
	return b.botService().WorkCloseBlockedSink()
}

func (b *Broker) workRemindedSink() func(context.Context, WorkerReminder, AssistantOwner) error {
	return b.botService().WorkRemindedSink()
}

func (b *Broker) rootChangedSink() func(context.Context, string) error {
	return b.botService().RootChangedSink()
}

func (b *Broker) rootDeliveredSink() func(context.Context, AssistantRootDelivery) error {
	return b.botService().RootDeliveredSink()
}

func (b *Broker) rootRemindedSink() func(context.Context, RootReminder, RootBotOwner) error {
	return b.botService().RootRemindedSink()
}

func (b *Broker) rootClosedSink() func(context.Context, AssistantRootClosure) error {
	return b.botService().RootClosedSink()
}

func (b *Broker) legacyRootOpenerFn() func(context.Context, RootBotOwner) (pa.Turn, error) {
	return b.botService().LegacyRootOpenerFn()
}

func (b *Broker) isPeerOriginTurn(ctx context.Context, bot pa.BotKey, turnID string) bool {
	return b.botService().IsPeerOriginTurn(ctx, bot, turnID)
}

func (b *Broker) botAgentFn() func(context.Context, string) (BotCaller, bool) {
	return b.botService().BotAgentFn()
}

func (b *Broker) botAgent(ctx context.Context, conversationID string) (BotCaller, bool) {
	return b.botService().BotAgent(ctx, conversationID)
}

func (b *Broker) closeBotRootFn() func(context.Context, RootAssignment) error {
	return b.botService().CloseBotRootFn()
}

func (b *Broker) cancelBotRootFn() func(context.Context, RootAssignment, string) error {
	return b.botService().CancelBotRootFn()
}

func (b *Broker) closeBotChildFn() func(context.Context, Record) error {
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

func runBotCompletedPush(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return botsvc.RunBotCompletedPush(ctx, b.botPushDelivery(), e)
}

func runBotDecisionPush(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return b.Bots.RunBotDecisionPush(ctx, b.botPushDelivery(), e, b.now)
}

func runBotDecisionRetract(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return botsvc.RunBotDecisionRetract(ctx, b.botPushDelivery(), b.Store, e)
}

func (b *Broker) holdBotDecisionPush(e ledger.Effect) bool {
	return b.Bots.HoldBotDecisionPush(e, b.now, MaxBotViewingHoldSeconds*time.Second)
}

const (
	EffectAssistantWorkCompleted = botsvc.EffectAssistantWorkCompleted
	EffectAssistantWorkLanding   = botsvc.EffectAssistantWorkLanding
	EffectAssistantWorkWaiting   = botsvc.EffectAssistantWorkWaiting
)

// runMutationEffects is assigned in init: the effect table's handlers call
// mutate, so mutate cannot name the runner in a package initializer.
var runMutationEffects func(*Broker, context.Context, []int64)

func init() {
	effectHandlers[work.DiscoveryHandoffEffect] = effectHandler{idempotent: true, run: runDiscoveryHandoff}
	runMutationEffects = func(b *Broker, ctx context.Context, ids []int64) { b.runRecorded(ctx, ids) }
	effectHandlers[EffectAssistantWorkCompleted] = effectHandler{idempotent: true, run: runAssistantWorkCompleted}
	effectHandlers[EffectAssistantWorkWaiting] = effectHandler{idempotent: true, run: runAssistantWorkWaiting}
	effectHandlers[EffectAssistantWorkLanding] = effectHandler{idempotent: true, run: runAssistantWorkLanding}
}

func runDiscoveryHandoff(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return botsvc.RunDiscoveryHandoff(ctx, &b.Bots, e, b.now)
}

func runAssistantWorkCompleted(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return botsvc.RunAssistantWorkCompleted(ctx, &b.Bots, e, b.botWorkDelivery, b.now)
}

func runAssistantWorkLanding(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return botsvc.RunAssistantWorkLanding(ctx, &b.Bots, e, b.botWorkDelivery, b.now)
}

func runAssistantWorkWaiting(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return botsvc.RunAssistantWorkWaiting(ctx, &b.Bots, e, b.botWorkDelivery, b.now)
}

func (b *Broker) botWorkDelivery(ctx context.Context, id string) (botsvc.WorkDelivery, error) {
	r, _, err := b.Record(ctx, id)
	if err != nil {
		return botsvc.WorkDelivery{}, err
	}
	d := botsvc.WorkDelivery{
		Owner: r.AssistantOwner, Review: r.AssistantReview, State: r.State, AwaitingReview: r.awaitingDispatcher(),
		FinishedAt: r.FinishedAt, AwaitingDialogSince: r.AwaitingDialogSince,
		Snapshot: func() AssistantWorkSnapshot { return AssistantWorkSnapshotOf(r) },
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

func AssistantWorkRefused(code pa.ErrorCode) bool { return botsvc.AssistantWorkRefused(code) }

func AssistantWorkGivenUp(s AssistantWorkSnapshot, code pa.ErrorCode) bool {
	return botsvc.AssistantWorkGivenUp(s, code)
}

func HostContext(ctx context.Context) context.Context { return botsvc.HostContext(ctx) }

type RootBotOwner = model.RootBotOwner
type rootDeliveryPayload = botsvc.RootDeliveryPayload

func AssistantRootLink(a RootAssignment) pa.WorkLink { return botsvc.AssistantRootLink(a) }
func RootDeliveryLink(link pa.WorkLink, id string, close session.ReportClose, files ...session.ReportFile) pa.WorkLink {
	return botsvc.RootDeliveryLink(link, id, close, files...)
}
func workReportFilesMeta(files []session.ReportFile) []pa.WorkReportFile {
	return botsvc.WorkReportFilesMeta(files)
}
func rootBotSection(owner RootBotOwner) string { return botsvc.RootBotSection(owner) }
func (b *Broker) RootAssignmentsForTerminals(ctx context.Context, terminals []string) ([]RootAssignment, error) {
	return botsvc.RootAssignmentsForTerminals(ctx, b.Store, terminals)
}
func (b *Broker) recordSessionDelivery(ctx context.Context, row session.Session, delivery rootDeliveryPayload, reportFiles []session.ReportFile, event ledger.Event, push ledger.Effect) error {
	return botsvc.RecordSessionDelivery(ctx, b.Store, b.reportFilesRoot(), func(ctx context.Context, ids []int64) { b.runRecorded(ctx, ids) }, row, delivery, reportFiles, event, push)
}
func RootExecutorMatchesWithProcessStart(a RootAssignment, row session.Session, processStart func(int) time.Time) bool {
	return botsvc.RootExecutorMatchesWithProcessStart(a, row, processStart)
}
func (b *Broker) launchAcceptedRoot(ctx context.Context, a RootAssignment, req RootAssignmentRequest, dir string) {
	launch, cancel := effectContext(ctx)
	go func() {
		defer cancel()
		b.finishRootAssignment(launch, a, req, dir)
		if rootChanged := b.rootChangedSink(); rootChanged != nil {
			outcome, done := recordContext(launch)
			defer done()
			if err := rootChanged(outcome, a.ID); err != nil {
				log.Printf("broker: Bot Root %s opening projection pending: %v", a.ID, err)
			}
		}
	}()
}

// parentRootAssignment associates a child dispatch with the Root executor
// already resolved for admission. Missing provenance leaves the link unknown.
func (b *Broker) parentRootAssignment(ctx context.Context, row session.Session) string {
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
func (b *Broker) RootExecutorMatches(a RootAssignment, row session.Session) bool {
	return RootExecutorMatchesWithProcessStart(a, row, b.processStartTime)
}

type BotRootCloseRefusal = botsvc.BotRootCloseRefusal

func (b *Broker) ownsAssistantWork(ctx context.Context, owner *AssistantOwner, actor pa.AssistantExecutionActor) bool {
	return b.Bots.OwnsWork(ctx, owner, actor)
}
func rootAssistantOwner(owner *RootBotOwner) *AssistantOwner { return botsvc.RootAssistantOwner(owner) }
func ownsAssistantCancel(owner *AssistantOwner, actor pa.AssistantExecutionActor) bool {
	return botsvc.OwnsCancel(owner, actor)
}

func (b *Broker) assistantCloseRoot(ctx context.Context, actor pa.AssistantExecutionActor, _ AssistantCurrent, a RootAssignment) (pa.WorkLink, error) {
	return botsvc.CloseRoot(ctx, &b.Bots, botsvc.RootClosePorts{
		Read: b.RootAssignmentByID,
		RecordVanished: func(ctx context.Context, a RootAssignment) error {
			return b.recordVanishedBotRoot(ctx, b.read(ctx), a)
		},
		DeliveryPending: errRootDeliveryPending,
	}, actor, a)
}

func (b *Broker) assistantCancelRoot(ctx context.Context, actor pa.AssistantExecutionActor, _ AssistantCurrent, a RootAssignment, reason string) (pa.WorkLink, error) {
	return botsvc.CancelRoot(ctx, &b.Bots, b.cancelRootAssignment, actor, a, reason)
}

// RequestBotRootClose pins a close to the delivered report and work-input revision.
func (b *Broker) RequestBotRootClose(ctx context.Context, a RootAssignment, reportID string) error {
	return botsvc.ChangeRootCloseRequest(ctx, b.Store, b.now, a.ID, reportID, &a.BotOwner.WorkInputRevision)
}

func (b *Broker) ClearBotRootClose(ctx context.Context, id, reportID string) error {
	return botsvc.ChangeRootCloseRequest(ctx, b.Store, b.now, id, reportID, nil)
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

func RootHasReport(a RootAssignment, conversation string, event ledger.Event) bool {
	return botsvc.RootHasReport(a, conversation, event)
}

func (b *Broker) RecordRootReminder(ctx context.Context, d RootReminder) error {
	return botsvc.RecordRootReminder(ctx, b.Store, b.now, d)
}

func runRootReminder(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	readers := botsvc.RootReminderReaders{Assignment: b.RootAssignmentByID, ResolveOpener: b.ResolveRootOpener, Events: b.Store.LatestEvents}
	return botsvc.RunRootReminder(ctx, &b.Bots, readers, b.now, e)
}

var errRootOpenerUnknown = botsvc.ErrRootOpenerUnknown

// ResolveRootOpener repairs pre-existing peer Roots using the dispatch
// command's receipt. New admissions already carry the actor's fence and turn.
func (b *Broker) ResolveRootOpener(ctx context.Context, a RootAssignment) (RootAssignment, error) {
	owner := a.BotOwner
	if owner == nil || owner.Fence.Key == owner.Command.Key {
		return a, nil
	}
	legacyOpener := b.legacyRootOpenerFn()
	if legacyOpener == nil {
		return a, errRootOpenerUnknown
	}
	turn, err := legacyOpener(HostContext(ctx), *owner)
	if err != nil {
		return a, err
	}
	if turn.ID == "" || turn.Fence.Key != owner.Command.Key || turn.Fence.Project != owner.Fence.Project || turn.Fence.ConversationID == "" {
		return a, errRootOpenerUnknown
	}
	return b.updateAssignment(ctx, a.ID, "root_assignment.opener_recovered", func(current *RootAssignment) {
		if current.BotOwner != nil && current.BotOwner.Fence == owner.Fence && current.BotOwner.Command == owner.Command {
			current.BotOwner.Fence, current.BotOwner.TurnID = turn.Fence, turn.ID
		}
	})
}

func rootOpenerEffectError(err error, age time.Duration) effectResult {
	return botsvc.RootOpenerEffectError(err, age)
}

const effectWorkCloseBlocked = botsvc.EffectWorkCloseBlocked
const eventWorkCloseRefused = botsvc.EventWorkCloseRefused

func init() {
	effectHandlers[effectWorkCloseBlocked] = effectHandler{idempotent: true, run: runWorkCloseBlocked}
}

func (b *Broker) RecordWorkCloseBlocked(ctx context.Context, terminal, conversation, reportID, code string, link pa.WorkLink) error {
	return botsvc.RecordWorkCloseBlocked(ctx, b.Store, b.now, terminal, conversation, reportID, code, link)
}

func runWorkCloseBlocked(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return botsvc.RunWorkCloseBlocked(ctx, &b.Bots, b.now, e)
}

type WorkerReminderConditions = model.WorkerReminderConditions

const (
	WorkerUnreportedIdle            = model.WorkerUnreportedIdle
	WorkerUnreportedStuck           = model.WorkerUnreportedStuck
	WorkerUnreportedDeliveryUnknown = model.WorkerUnreportedDeliveryUnknown
	WorkerUnreportedEarlyIdle       = model.WorkerUnreportedEarlyIdle
)

type WorkerReminders = model.WorkerReminders

const effectWorkerReminder = botsvc.EffectWorkerReminder

func init() {
	effectHandlers[effectWorkerReminder] = effectHandler{idempotent: true, run: runWorkerReminder}
}

// WorkerExpectedRound returns the active report round a Bot child is expected
// to submit next (1 when continuation is disabled).
func (r Record) WorkerExpectedRound() int {
	if r.AssistantReview != nil {
		return r.expectedReportRound()
	}
	return 1
}

// WorkerRoundStartedAt returns the durable start timestamp of the active round.
func (r Record) WorkerRoundStartedAt() time.Time {
	if r.AssistantReview != nil {
		if !r.AssistantReview.RoundStartedAt.IsZero() {
			return r.AssistantReview.RoundStartedAt
		}
		if !r.AssistantReview.ReportedAt.IsZero() {
			return r.AssistantReview.ReportedAt
		}
	}
	if !r.AcceptedAt.IsZero() {
		return r.AcceptedAt
	}
	return r.SpawnedAt
}

// SameAssistantWorkSession reports whether s is the exact Session bound to r.
func SameAssistantWorkSession(r Record, s session.Session) bool {
	return sameAssistantWorkSession(r, s)
}

func workerReminderView(r Record) botsvc.WorkerReminderView {
	return botsvc.WorkerReminderView{
		BotWorker: r.botWorker(), State: r.State, AwaitingDialogSince: r.AwaitingDialogSince,
		AwaitingReview: r.awaitingDispatcher(), Review: r.AssistantReview, ExpectedRound: r.WorkerExpectedRound(),
		Owner: r.AssistantOwner, Conversation: r.ChildConversationID,
	}
}

func workerReminderEligible(r Record, round int) bool {
	return botsvc.WorkerReminderEligible(workerReminderView(r), round)
}

// LiveBotChildren returns briefed Bot-owned child tasks currently eligible for
// proactive unreported-work observation, skipping tasks waiting on a callback.
func (b *Broker) LiveBotChildren(ctx context.Context) ([]Record, error) {
	live, err := b.liveTasks(ctx)
	if err != nil {
		return nil, err
	}
	waitingOnCallback := map[[2]string]bool{}
	for _, r := range live {
		if r.Callback != nil && r.Root != nil {
			waitingOnCallback[[2]string{r.Callback.CallingSessionID, r.Root.SessionID}] = true
		}
	}
	var out []Record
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
func (b *Broker) RecordWorkerReminder(ctx context.Context, d WorkerReminder) error {
	if d.Conditions == 0 || d.Round < 1 {
		return nil
	}
	_, ids, err := b.mutateTx(ctx, d.TaskID, "task.worker_reminded", func(_ ports.BrokerTaskTx, r *Record) ([]ledger.Effect, error) {
		if !workerReminderEligible(*r, d.Round) {
			return nil, errUnchanged
		}
		reminders, effect, err := botsvc.ReserveWorkerReminder(d, r.WorkerReminders)
		if err != nil {
			return nil, err
		}
		if reminders == nil {
			return nil, errUnchanged
		}
		r.WorkerReminders = reminders
		return []ledger.Effect{effect}, nil
	})
	if err != nil {
		if errors.Is(err, errUnchanged) {
			return nil
		}
		return err
	}
	b.runRecorded(ctx, ids)
	return nil
}

func runWorkerReminder(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	read := func(ctx context.Context, id string) (botsvc.WorkerReminderView, error) {
		r, _, err := b.Record(ctx, id)
		return workerReminderView(r), err
	}
	return botsvc.RunWorkerReminder(ctx, &b.Bots, read, b.now, e)
}

// ObserveAssistantWorkSession reads the current live state and scrubbed recent
// output of a child task or Bot-opened Root owned by actor. It never mutates,
// resumes or wakes the target Session.
func (b *Broker) ObserveAssistantWorkSession(ctx context.Context, actor pa.AssistantExecutionActor, taskID string) (*pa.WorkSessionObservation, error) {
	if _, err := b.assistantAuthority().Verify(ctx, actor, pa.ReadWork); err != nil {
		return nil, err
	}
	if !IsTaskID(taskID) {
		return nil, assistantFailure(pa.Invalid, "task_id")
	}
	r, _, err := b.Record(ctx, taskID)
	if err == nil {
		if !b.ownsAssistantWork(ctx, r.AssistantOwner, actor) {
			return nil, assistantFailure(pa.ScopeDenied, "work_owner")
		}
		return b.observeChildWorkSession(ctx, r), nil
	}
	if !isNotFound(err) {
		return nil, err
	}
	a, rootErr := b.RootAssignmentByID(ctx, taskID)
	if rootErr != nil {
		return nil, rootErr
	}
	if !b.ownsAssistantWork(ctx, rootAssistantOwner(a.BotOwner), actor) {
		return nil, assistantFailure(pa.ScopeDenied, "work_owner")
	}
	return b.observeRootWorkSession(ctx, a), nil
}

func (b *Broker) botSessionObservation() botsvc.SessionObservation {
	obs := botsvc.SessionObservation{ProcessStart: b.processStartTime, Now: b.now}
	if b.Live != nil || b.Reading != nil {
		obs.Lookup = func(ctx context.Context, terminal, backend string) (session.Session, bool, bool) {
			rd := b.read(ctx)
			s, ok := rd.session(terminal)
			return s, ok, rd.sourceComplete(backend)
		}
	}
	if b.Sessions != nil {
		obs.Tail = b.Sessions.WorkSessionTail
	}
	return obs
}

func (b *Broker) observeChildWorkSession(ctx context.Context, r Record) *pa.WorkSessionObservation {
	input := botsvc.ChildObservation{State: r.State, AwaitingDialogSince: r.AwaitingDialogSince, Executor: botChildExecutor(r)}
	if r.AssistantReview != nil {
		input.DeliveryUnknown = r.AssistantReview.DeliveryUnknown
		if !r.State.Terminal() {
			input.ExpectedReportRound = r.expectedReportRound()
		}
	}
	return botsvc.ObserveChildWorkSession(ctx, b.botSessionObservation(), input)
}

func (b *Broker) observeRootWorkSession(ctx context.Context, a RootAssignment) *pa.WorkSessionObservation {
	return botsvc.ObserveRootWorkSession(ctx, b.botSessionObservation(), a)
}

func (b *Broker) RootConversationMatches(ctx context.Context, a RootAssignment, conversationID string) bool {
	return botsvc.RootConversationMatches(ctx, b.botSessionObservation(), a, conversationID)
}

func botChildExecutor(r Record) botsvc.ChildExecutor {
	return botsvc.ChildExecutor{Terminal: r.ChildTerminalID, Conversation: r.ChildConversationID, Assistant: r.Assistant, Backend: r.ChildBackend}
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
func (b *Broker) AssistantMessageWork(ctx context.Context, actor pa.AssistantExecutionActor, taskID, text, key string) (Relayed, error) {
	current, err := b.assistantAuthority().Verify(ctx, actor, pa.DispatchWork)
	if err != nil {
		return Relayed{}, err
	}
	ctx, done := actor.WorkContext(ctx)
	defer done()
	key, err = botsvc.ValidateMessageRequest(taskID, text, key)
	if err != nil {
		return Relayed{}, err
	}
	r, _, err := b.Record(ctx, taskID)
	owner := r.AssistantOwner
	var root RootAssignment
	if isNotFound(err) {
		root, err = b.RootAssignmentByID(ctx, taskID)
		owner = rootAssistantOwner(root.BotOwner)
	}
	if err != nil {
		return Relayed{}, err
	}
	if !b.ownsAssistantWork(ctx, owner, actor) {
		return Relayed{}, assistantFailure(pa.ScopeDenied, "work_owner")
	}

	// The receipt belongs to the owning Bot conversation, so its keys never
	// collide with a terminal's `clawdline send` keys or another Bot's.
	receipt, digest := botsvc.WorkMessageReceipt(ScopeMessages, owner.Fence, taskID, text, key)
	claim, err := b.Store.ClaimReceipt(ctx, receipt, digest, requestreceipt.Policy{}, b.now())
	if err != nil {
		return Relayed{}, storeError(err)
	}
	// A replay answers from the receipt even after the task has ended, so an
	// uncertain first call can be resolved under its original key.
	if answered, err, done := b.claimed(ctx, receipt, claim); done {
		return answered, err
	}
	recorded := false
	defer func() {
		if !recorded {
			_ = b.Store.ReleaseReceipt(context.WithoutCancel(ctx), receipt)
		}
	}()

	var target session.Session
	var review *Record
	var message messageEffect
	if root.ID != "" {
		if root.Closure != nil || root.State == AssignmentFailed {
			return Relayed{}, assistantFailure(pa.Expired, "work_finished")
		}
		if root.State != AssignmentBriefed || root.Executor == nil {
			return Relayed{}, assistantFailure(pa.Offline, "work_not_running")
		}
		target, _ = b.read(ctx).session(root.Executor.TerminalID)
		if !b.sameAssistantRootWorkSession(root, target) {
			return Relayed{}, assistantFailure(pa.Offline, "work_session")
		}
		message.WorkRoot, message.WorkConversation = root.ID, target.ConversationID
	} else {
		target, err = b.assistantChildMessageTarget(ctx, &r)
		if err != nil {
			return Relayed{}, err
		}
		if r.AssistantReview != nil && !r.State.Terminal() {
			review = &r
		} else if r.State.Terminal() {
			message.WorkTask, message.WorkFinished = r.ID, true
		}
	}
	if b.isChoosing(ctx, target.ID) {
		return Relayed{}, assistantFailure(pa.CapacityFull, "work_session_menu")
	}
	sender := botsvc.WorkMessageSender(current.BotAgent, owner.BotName, target, taskID)
	source := messageSource{ID: sender.ID, Assistant: sender.Assistant, Label: sender.Label}
	body := botsvc.AssistantWorkMessageBody(sender.Name, text)
	if review != nil {
		round := r.AssistantReview.Round
		if r.awaitingDispatcher() {
			if round > pa.MaxWorkContinuations {
				return Relayed{}, assistantFailure(pa.CapacityFull, "work_continuations")
			}
			// Keep the previous result in the Bot's chat before starting another round.
			workChanged := b.workChangedSink()
			if workChanged == nil {
				return Relayed{}, assistantFailure(pa.Offline, "work_result_sink")
			}
			if err := workChanged(HostContext(ctx), AssistantWorkSnapshotOf(r)); err != nil {
				return Relayed{}, pa.NotSent(err, "work_result_sink")
			}
			round++
		}
		body = b.assistantRoundInstruction(r, round) + "\n\n" + body
	}
	if r.canAmendWorkClose() {
		revision := r.WorkInputRevision
		message.ExpectedWorkInputRevision = &revision
		command := fmt.Sprintf("clawdline session report --task-dir %q --close-revision %d --summary %q --close ready", b.Resources.Tasks.Path(r.ID), revision+1, "Ready to close.")
		body = "To amend only this finished task's close decision, use the task credential with:\n" + command +
			"\nUse --close keep with --close-reason to keep it open. / 只更正已完成任務的關閉決策時，請用上述指令。若要保留，改用 --close keep 並附 --close-reason。\n\n" + body
	}
	if err := b.recheckAssistantTurn(ctx, actor); err != nil {
		return Relayed{}, err
	}
	message.Source, message.Target = source.ID, target.ID
	answer, durable, err := b.typeMessage(ctx, receipt, source, message, body, review)
	recorded = durable
	return answer, err
}

func (b *Broker) assistantChildMessageTarget(ctx context.Context, r *Record) (session.Session, error) {
	finished := r.State.Terminal()
	if !finished && (r.State != StateBriefed || r.ChildTerminalID == "") {
		return session.Session{}, assistantFailure(pa.Offline, "work_not_running")
	}
	rd := b.read(ctx)
	target, ok := rd.session(r.ChildTerminalID)
	if finished {
		if !ok || !sameAssistantWorkSession(*r, target) {
			return session.Session{}, assistantFailure(pa.Expired, "work_finished")
		}
		closing, err := b.Store.Effects(ctx, EffectCloseChild, r.ID)
		if err != nil {
			return session.Session{}, storeError(err)
		}
		if len(closing) != 0 {
			return session.Session{}, assistantFailure(pa.Expired, "work_finished")
		}
	}
	if r.AssistantReview != nil && !finished {
		if r.assistantReviewExpired(b.now()) || assistantWorkerGone(rd, *r) {
			return session.Session{}, assistantFailure(pa.Expired, "work_finished")
		}
		*r = b.noteChildConversation(ctx, rd, *r)
		if !sameAssistantWorkSession(*r, target) {
			return session.Session{}, assistantFailure(pa.Offline, "work_session")
		}
	}
	if !ok || !target.IsAssistant() {
		return session.Session{}, assistantFailure(pa.Offline, "work_session")
	}
	return target, nil
}

const AssistantWorkMessageSourcePrefix = botsvc.AssistantWorkMessageSourcePrefix

func AssistantWorkMessageBody(botName, text string) string {
	return botsvc.AssistantWorkMessageBody(botName, text)
}

func (b *Broker) rootWorkProcessMatcher() func(RootAssignment, session.Session) bool {
	if b.Sessions == nil {
		return nil
	}
	return b.Sessions.MatchRootWorkProcess
}

func (b *Broker) sameAssistantRootWorkSession(root RootAssignment, target session.Session) bool {
	return botsvc.SameRootWorkSession(root, target, b.rootWorkProcessMatcher())
}

func (b *Broker) checkAssistantRootWorkMessage(ctx context.Context, m messageEffect, target session.Session) *Refusal {
	root, err := b.RootAssignmentByID(ctx, m.WorkRoot)
	return botsvc.CheckRootWorkMessage(root, err, m.WorkConversation, target, b.rootWorkProcessMatcher())
}
