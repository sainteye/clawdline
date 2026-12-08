package orchestrator

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/project"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func CarriedByHand(id string) string { return beatsvc.CarriedByHand(id) }

const DoDispose = beatsvc.DoDispose
const DoLandOrAbandon = beatsvc.DoLandOrAbandon
const DoNothingToLand = beatsvc.DoNothingToLand

var ErrReclaimRunning = beatsvc.ErrReclaimRunning

type Executor = beatsvc.Executor

const ExecutorMissing = beatsvc.ExecutorMissing
const ExecutorNotSeen = beatsvc.ExecutorNotSeen
const ExecutorObserved = beatsvc.ExecutorObserved

type InventoryRow = beatsvc.InventoryRow

type InventoryTiming = beatsvc.InventoryTiming

type LandingDetection = beatsvc.LandingDetection

func LandingOwnershipOf(r brokerstate.Record, rd beatsvc.LandingReading) beatsvc.LandingOwnership {
	return beatsvc.LandingOwnershipOf(r, rd)
}

type LandingReading = beatsvc.LandingReading
type LandingSession = beatsvc.LandingSession

const LingerDefault = beatsvc.LingerDefault
const LingerReasonPersonMessage = beatsvc.LingerReasonPersonMessage
const MergedBranchRetentionSecondsLimit = beatsvc.MergedBranchRetentionSecondsLimit

func NoticeKind(r brokerstate.Record) string { return beatsvc.NoticeKind(r) }

const OpeningStuckSecondsLimit = beatsvc.OpeningStuckSecondsLimit
const OwnershipNotObserved = beatsvc.OwnershipNotObserved
const OwnershipObservedOther = beatsvc.OwnershipObservedOther
const OwnershipObservedReady = beatsvc.OwnershipObservedReady
const OwnershipObservedWorking = beatsvc.OwnershipObservedWorking
const OwnershipTaskStillLive = beatsvc.OwnershipTaskStillLive
const OwnershipUnknown = beatsvc.OwnershipUnknown

func ParseClaims(raw string) []string { return beatsvc.ParseClaims(raw) }

type PauseRequest = beatsvc.PauseRequest
type PauseView = beatsvc.PauseView
type PendingLanding = beatsvc.PendingLanding

func PreservationBranch(taskID string) string            { return beatsvc.PreservationBranch(taskID) }
func ProcessTableReadStatus() (active int, stalled bool) { return beatsvc.ProcessTableReadStatus() }

const ReasonHandoffOpenTimeout = beatsvc.ReasonHandoffOpenTimeout
const ReasonTerminalOpenTimeout = beatsvc.ReasonTerminalOpenTimeout

func ReminderWire(r brokerstate.Record) (string, error) { return beatsvc.ReminderWire(r) }

const SeenByLanding = beatsvc.SeenByLanding
const SeenByProposal = beatsvc.SeenByProposal

type TabEnd = beatsvc.TabEnd

func TabPlanSentence(p brokerstate.TabPlan) string { return beatsvc.TabPlanSentence(p) }

type TabPolicy = beatsvc.TabPolicy

const TabSettingCloseTab = beatsvc.TabSettingCloseTab
const TabSettingLinger = beatsvc.TabSettingLinger

func Unverifiable(l *brokerstate.Landing) bool { return beatsvc.Unverifiable(l) }

const UnverifiedBase = beatsvc.UnverifiedBase
const UnverifiedDelivery = beatsvc.UnverifiedDelivery
const UnverifiedNotCarried = beatsvc.UnverifiedNotCarried
const UnverifiedNotOn = beatsvc.UnverifiedNotOn
const UnverifiedNothing = beatsvc.UnverifiedNothing
const UnverifiedPredates = beatsvc.UnverifiedPredates
const UnverifiedReverted = beatsvc.UnverifiedReverted

type Visibility = beatsvc.Visibility

const VisibilityLive = beatsvc.VisibilityLive
const VisibilitySettled = beatsvc.VisibilitySettled
const VisibilityUnlanded = beatsvc.VisibilityUnlanded
const VisibilityUnmerged = beatsvc.VisibilityUnmerged
const VisibilityUnreadable = beatsvc.VisibilityUnreadable
const WhyBranchCheckedOut = beatsvc.WhyBranchCheckedOut
const WhyBranchEmpty = beatsvc.WhyBranchEmpty
const WhyBranchNotAncestor = beatsvc.WhyBranchNotAncestor
const WhyMergedClean = beatsvc.WhyMergedClean

func WirePause(p ledger.PauseRow) beatsvc.PauseView { return beatsvc.WirePause(p) }
func WithInventoryTiming(ctx context.Context, t *beatsvc.InventoryTiming) context.Context {
	return beatsvc.WithInventoryTiming(ctx, t)
}
func AckWaitDelay(attempts int) time.Duration { return brokerstate.AckWaitDelay(attempts) }

type Assignment = model.Assignment

const AssignmentAccepted = model.AssignmentAccepted
const AssignmentAwaitingDialog = model.AssignmentAwaitingDialog
const AssignmentBriefed = model.AssignmentBriefed
const AssignmentFailed = model.AssignmentFailed
const AssignmentTerminalOpened = model.AssignmentTerminalOpened

type AssistantAuthority = botsvc.AssistantAuthority
type AssistantAuthorityOptions = botsvc.AssistantAuthorityOptions
type AssistantBridge = botsvc.AssistantBridge
type AssistantBridgeFuncs = botsvc.AssistantBridgeFuncs
type AssistantCurrent = botsvc.AssistantCurrent
type AssistantOwner = model.AssistantOwner
type AssistantQuotaDecision = brokerstate.AssistantQuotaDecision
type AssistantQuotaSnapshot = brokerstate.AssistantQuotaSnapshot
type AssistantQuotaWindow = brokerstate.AssistantQuotaWindow
type AssistantReview = model.AssistantReview
type AssistantRootClosure = botsvc.AssistantRootClosure
type AssistantRootDelivery = botsvc.AssistantRootDelivery

type AssistantWorkSnapshot = botsvc.AssistantWorkSnapshot

const AttemptLimit = brokerstate.AttemptLimit

type BotCaller = botsvc.BotCaller
type BotLifecycleHost = botsvc.BotLifecycleHost[brokerstate.Record]
type BotLifecycleHostFuncs = botsvc.BotLifecycleHostFuncs[brokerstate.Record]
type BotRootCloseRefusal = botsvc.BotRootCloseRefusal
type BotService = botsvc.Service[brokerstate.Record]

func BranchName(id string) string { return resourcesvc.BranchName(id) }

type Briefing = brokerstate.Briefing
type BrokerStorePort = brokerstate.BrokerStorePort
type Callback = model.Callback

const CallbackCommandLimit = brokerstate.CallbackCommandLimit
const CallbackLogLimit = brokerstate.CallbackLogLimit
const CallbackRetentionDays = brokerstate.CallbackRetentionDays
const CallbackTailLimit = brokerstate.CallbackTailLimit

type Cancellation = brokerstate.Cancellation
type CapacityPush = outboxsvc.CapacityPush

func CheckMilestoneSummary(data []byte) []outboxsvc.MilestoneProblem {
	return brokerstate.CheckMilestoneSummary(data)
}
func ChildSessionName(taskID string) string { return brokerstate.ChildSessionName(taskID) }
func Choosing(screen string, assistant session.Assistant) bool {
	return brokerstate.Choosing(screen, assistant)
}

type Completion = outboxsvc.Completion[brokerstate.Record]

const ComposerDraft = outboxsvc.ComposerDraft
const ComposerEmpty = outboxsvc.ComposerEmpty
const ComposerNone = outboxsvc.ComposerNone
const ComposerQueued = outboxsvc.ComposerQueued

type ComposerState = outboxsvc.ComposerState

func Decode(raw json.RawMessage) (brokerstate.Record, error) { return brokerstate.Decode(raw) }

const EffectArchiveConversation = outboxsvc.EffectArchiveConversation
const EffectAssistantRootClosed = brokerstate.EffectAssistantRootClosed
const EffectAssistantRootDelivered = botsvc.EffectAssistantRootDelivered
const EffectAssistantRootReconciled = brokerstate.EffectAssistantRootReconciled
const EffectAssistantWorkCompleted = botsvc.EffectAssistantWorkCompleted
const EffectAssistantWorkLanding = botsvc.EffectAssistantWorkLanding
const EffectAssistantWorkWaiting = botsvc.EffectAssistantWorkWaiting
const EffectCapacityPush = outboxsvc.EffectCapacityPush
const EffectCloseChild = brokerstate.EffectCloseChild
const EffectDeadLetterPush = outboxsvc.EffectDeadLetterPush
const EffectFanoutCompletedPush = outboxsvc.EffectFanoutCompletedPush
const EffectHumanInterventionPush = outboxsvc.EffectHumanInterventionPush
const EffectMessage = outboxsvc.EffectMessage
const EffectPauseDelivery = brokerstate.EffectPauseDelivery
const EffectPlanReviewDocument = brokerstate.EffectPlanReviewDocument
const EffectSessionDeliveryPush = outboxsvc.EffectSessionDeliveryPush
const EffectWaitDelivery = brokerstate.EffectWaitDelivery
const EffectWaitingPush = outboxsvc.EffectWaitingPush
const EffectWorkItemCompletedPush = outboxsvc.EffectWorkItemCompletedPush
const EffectWorktree = brokerstate.EffectWorktree

var ErrEffectInsideWrite = outboxsvc.ErrEffectInsideWrite

type ErrOwedIncomplete = outboxsvc.ErrOwedIncomplete
type GateOrigin = brokerstate.GateOrigin
type GateScratch = resourcesvc.GateScratch
type GitPort = resourcesvc.GitPort
type Graph = outboxsvc.Graph

type GraphNode = outboxsvc.GraphNode
type GraphNodeView = outboxsvc.GraphNodeView
type GraphView = outboxsvc.GraphView
type Handoff = brokerstate.Handoff

const HandoffDelivered = brokerstate.HandoffDelivered

type HandoffInput = brokerstate.HandoffInput

const HandoffOpening = brokerstate.HandoffOpening
const HandoffPackageRetentionSecondsLimit = brokerstate.HandoffPackageRetentionSecondsLimit
const HandoffPackageSweepLimit = brokerstate.HandoffPackageSweepLimit
const HandoffSpawnFailed = brokerstate.HandoffSpawnFailed

func HashSecret(secret string) string { return brokerstate.HashSecret(secret) }

const HeaderMachine = beatsvc.HeaderMachine
const HeaderTaskSecret = beatsvc.HeaderTaskSecret

func HostContext(ctx context.Context) context.Context { return botsvc.HostContext(ctx) }

type HumanInterventionPush = outboxsvc.HumanInterventionPush
type Inventory = outboxsvc.Inventory

func InventoryPayload(inv outboxsvc.Inventory) map[string]any {
	return brokerstate.InventoryPayload(inv)
}
func IsTaskID(v string) bool      { return model.IsTaskID(v) }
func IsUnreadable(err error) bool { return brokerstate.IsUnreadable(err) }

const IsolationNone = brokerstate.IsolationNone
const IsolationWorktree = brokerstate.IsolationWorktree

type Landing = brokerstate.Landing

const LandingAbandoned = model.LandingAbandoned
const LandingIncorporated = model.LandingIncorporated
const LandingLanded = model.LandingLanded
const LandingNothingToLand = model.LandingNothingToLand
const LandingPending = model.LandingPending

type LandingRequest = brokerstate.LandingRequest
type LandingSettlement = brokerstate.LandingSettlement
type LandingState = model.LandingState
type LaunchPort = brokerstate.LaunchPort
type LaunchPortFuncs = brokerstate.LaunchPortFuncs
type LeaseHolder = brokerstate.LeaseHolder

const LeaseQueueLimit = brokerstate.LeaseQueueLimit

type LeaseRequest = brokerstate.LeaseRequest

const LeaseShared = brokerstate.LeaseShared

type LeaseView = brokerstate.LeaseView

const LeaseWorktree = brokerstate.LeaseWorktree

func LineOf(r brokerstate.Record) (workID string, from string, bound bool) {
	return brokerstate.LineOf(r)
}

const MaxCallbackArgs = brokerstate.MaxCallbackArgs
const MaxCallbacksPerMachine = brokerstate.MaxCallbacksPerMachine
const MaxCallbacksPerRoot = brokerstate.MaxCallbacksPerRoot

func MilestoneHandoffLine(dir string) string { return outboxsvc.MilestoneHandoffLine(dir) }

type MilestoneProblem = outboxsvc.MilestoneProblem

var MilestoneSections = brokerstate.MilestoneSections

const MilestoneSummaryLimit = brokerstate.MilestoneSummaryLimit

func NewSecret() string { return brokerstate.NewSecret() }

type Notice = model.Notice

const NoticeAcknowledged = model.NoticeAcknowledged
const NoticeDeadLetter = model.NoticeDeadLetter
const NoticeDelivered = model.NoticeDelivered

type NoticeError = model.NoticeError

const NoticePending = model.NoticePending

type NoticeState = model.NoticeState

type NotificationPort = outboxsvc.NotificationPort
type NotificationPortFuncs = brokerstate.NotificationPortFuncs
type Obligation = model.Obligation

const ObligationLive = model.ObligationLive
const ObligationOrphaned = model.ObligationOrphaned
const ObligationUnknown = model.ObligationUnknown

type OutboxService = outboxsvc.Service[brokerstate.Record]
type OutboxStorePort = brokerstate.OutboxStorePort
type OwnedChild = brokerstate.OwnedChild
type OwnedChildOp = brokerstate.OwnedChildOp

const OwnedChildOpCloseChild = brokerstate.OwnedChildOpCloseChild
const OwnedChildOpOpenChild = brokerstate.OwnedChildOpOpenChild
const OwnedChildOpOpenSession = brokerstate.OwnedChildOpOpenSession
const OwnedChildOpOpenSessionFor = brokerstate.OwnedChildOpOpenSessionFor

type OwnedChildPort = brokerstate.OwnedChildPort
type OwnedChildPortFuncs = brokerstate.OwnedChildPortFuncs
type Prepare = outboxsvc.Prepare
type ProcessPort = brokerstate.ProcessPort
type ProcessPortFuncs = brokerstate.ProcessPortFuncs

const Protocol = brokerstate.Protocol

type Pulse = brokerstate.Pulse
type PushDestination = outboxsvc.PushDestination

func ReadComposer(screen string, assistant session.Assistant) outboxsvc.ComposerState {
	return brokerstate.ReadComposer(screen, assistant)
}

type ReclaimDecision = resourcesvc.ReclaimDecision

const ReclaimGraceDefault = resourcesvc.ReclaimGraceDefault
const ReclaimKept = resourcesvc.ReclaimKept
const ReclaimPreserved = resourcesvc.ReclaimPreserved
const ReclaimRemoved = resourcesvc.ReclaimRemoved

type ReclaimReport = resourcesvc.ReclaimReport

const ReclaimTaskArtifacts = resourcesvc.ReclaimTaskArtifacts
const ReclaimTaskDir = resourcesvc.ReclaimTaskDir
const ReclaimWorktree = resourcesvc.ReclaimWorktree
const ReclaimWouldPreserve = resourcesvc.ReclaimWouldPreserve
const ReclaimWouldRemove = resourcesvc.ReclaimWouldRemove

type Record = brokerstate.Record
type Refusal = model.Refusal
type Relayed = outboxsvc.Relayed

var Remedies = beatsvc.Remedies

type Remedy = beatsvc.Remedy

func RemedyFor(code string, known map[string]any) (beatsvc.Remedy, bool) {
	return beatsvc.RemedyFor(code, known)
}

const ReminderKind = model.ReminderKind

func RepoSlug(repo string) string { return resourcesvc.RepoSlug(repo) }

const ResourceCompile = brokerstate.ResourceCompile

type ResourceFSPort = resourcesvc.ResourceFSPort

const ResourceLanding = brokerstate.ResourceLanding

func ResourceOwnerScope() taskresources.Scope { return resourcesvc.ResourceOwnerScope() }

const ResourceRestart = brokerstate.ResourceRestart

type ResourceService = resourcesvc.Service

func RetryDelay(attempts int) time.Duration { return model.RetryDelay(attempts) }

type RootAssignment = model.RootAssignment

const RootAssignmentCacheRetentionSecondsLimit = brokerstate.RootAssignmentCacheRetentionSecondsLimit

type RootAssignmentClosure = model.RootAssignmentClosure
type RootAssignmentRequest = brokerstate.RootAssignmentRequest
type RootBotOwner = model.RootBotOwner
type RootCleanupEligibility = model.RootCleanupEligibility
type RootRef = model.RootRef
type RootReminder = botsvc.RootReminder

const RootWorktreeRetentionSecondsLimit = brokerstate.RootWorktreeRetentionSecondsLimit

var ScanStorageBreakdown = brokerstate.ScanStorageBreakdown

type SessionObserverPortFuncs = brokerstate.SessionObserverPortFuncs
type SettingsPolicyPortFuncs = brokerstate.SettingsPolicyPortFuncs

func SettleState(status string) model.State { return brokerstate.SettleState(status) }

const SettlementCarried = brokerstate.SettlementCarried
const SettlementEmpty = brokerstate.SettlementEmpty
const SettlementUnreadable = brokerstate.SettlementUnreadable

func ShowCommand(id string, noticeID string) string { return outboxsvc.ShowCommand(id, noticeID) }

type SquadPortFuncs = brokerstate.SquadPortFuncs

const StageAcknowledged = outboxsvc.StageAcknowledged
const StageDelivered = outboxsvc.StageDelivered
const StageObserved = outboxsvc.StageObserved

func StashReboundIn(keybindings []byte) bool { return beatsvc.StashReboundIn(keybindings) }
func StashShown(screen string) bool          { return beatsvc.StashShown(screen) }

type State = model.State

const StateBriefed = model.StateBriefed
const StateCancelled = model.StateCancelled
const StateFailure = model.StateFailure
const StateQueued = model.StateQueued
const StateSpawnFailed = model.StateSpawnFailed
const StateSpawning = model.StateSpawning
const StateSuccess = model.StateSuccess
const StateTimeout = model.StateTimeout
const StateUnreadable = brokerstate.StateUnreadable

func StorageBreakdownCategoryCount() int { return resourcesvc.StorageBreakdownCategoryCount() }

const StorageBreakdownCategorySecondsLimit = brokerstate.StorageBreakdownCategorySecondsLimit

type TabPlan = brokerstate.TabPlan

const TabRuleCancelled = brokerstate.TabRuleCancelled
const TabRuleLinger = brokerstate.TabRuleLinger
const TabRuleLingerOff = brokerstate.TabRuleLingerOff
const TabRuleScheduleAlways = brokerstate.TabRuleScheduleAlways
const TabRuleScheduleNever = brokerstate.TabRuleScheduleNever
const TabRuleScheduleOnSuccess = brokerstate.TabRuleScheduleOnSuccess
const TabRuleSpawnFailed = brokerstate.TabRuleSpawnFailed
const TabRuleUnfinished = brokerstate.TabRuleUnfinished

func TaskFactsOf(r brokerstate.Record) work.TaskFacts { return brokerstate.TaskFactsOf(r) }

const TaskKindSupportAnswer = brokerstate.TaskKindSupportAnswer
const TaskKindVerificationGate = brokerstate.TaskKindVerificationGate

type TaskWindow = outboxsvc.TaskWindow[brokerstate.Record]
type TerminalOp = brokerstate.TerminalOp

const TerminalOpScreen = brokerstate.TerminalOpScreen
const TerminalOpSubmitHeld = brokerstate.TerminalOpSubmitHeld
const TerminalOpType = brokerstate.TerminalOpType
const TerminalOpTypeBoundWork = brokerstate.TerminalOpTypeBoundWork
const TerminalOpTypePrepared = brokerstate.TerminalOpTypePrepared

type TerminalPort = brokerstate.TerminalPort
type TerminalPortFuncs = brokerstate.TerminalPortFuncs
type TodoFilter = brokerstate.TodoFilter
type TodoPage = brokerstate.TodoPage

const TodosClosed = brokerstate.TodosClosed
const TodosOutstanding = brokerstate.TodosOutstanding

type Unreadable = outboxsvc.Unreadable
type WaitingPush = outboxsvc.WaitingPush

const WhyArtifactRetention = resourcesvc.WhyArtifactRetention
const WhyCallbackFiles = resourcesvc.WhyCallbackFiles
const WhyChanged = resourcesvc.WhyChanged
const WhyCommittedOnBranch = resourcesvc.WhyCommittedOnBranch
const WhyEmpty = resourcesvc.WhyEmpty
const WhyEndUnknown = resourcesvc.WhyEndUnknown
const WhyFiltered = resourcesvc.WhyFiltered
const WhyGrace = resourcesvc.WhyGrace
const WhyLanded = resourcesvc.WhyLanded
const WhyLandingUnsettled = resourcesvc.WhyLandingUnsettled
const WhyLive = resourcesvc.WhyLive
const WhyNested = resourcesvc.WhyNested
const WhyOutputsUnverified = resourcesvc.WhyOutputsUnverified
const WhyOwnerPresent = resourcesvc.WhyOwnerPresent
const WhyOwnerUnknown = resourcesvc.WhyOwnerUnknown
const WhyPathNotOwned = resourcesvc.WhyPathNotOwned
const WhyPinned = resourcesvc.WhyPinned
const WhyPreserveFail = resourcesvc.WhyPreserveFail
const WhyPreserved = resourcesvc.WhyPreserved
const WhyReclaimDeadline = resourcesvc.WhyReclaimDeadline
const WhyRemoveFailed = resourcesvc.WhyRemoveFailed
const WhyUnreadable = resourcesvc.WhyUnreadable
const WhyUnrecorded = resourcesvc.WhyUnrecorded
const WhyWorkScratch = resourcesvc.WhyWorkScratch

type WorkCloseBlocked = botsvc.WorkCloseBlocked
type WorkItemCompletedPush = outboxsvc.WorkItemCompletedPush
type WorkerReminder = botsvc.WorkerReminder
type WorkerReminders = model.WorkerReminders
type Worktree = brokerstate.Worktree

const AcceptSecretEnv = dispatchsvc.AcceptSecretEnv

func AssignmentBrief(id string, a model.Assignment, persona string, personaFile string, language ...string) string {
	return dispatchsvc.AssignmentBrief(id, a, persona, personaFile, language...)
}
func AssignmentFieldLimit() int { return dispatchsvc.AssignmentFieldLimit() }
func AssignmentLabelLimit() int { return dispatchsvc.AssignmentLabelLimit() }
func AssignmentLine(id string, path string, language ...string) string {
	return dispatchsvc.AssignmentLine(id, path, language...)
}
func AutoCompactBounds() (lo int64, hi int64) { return dispatchsvc.AutoCompactBounds() }

const AutoCompactEnv = dispatchsvc.AutoCompactEnv

func BriefingBlock(b *brokerstate.Briefing) string { return dispatchsvc.BriefingBlock(b) }
func CallbackCommand(r brokerstate.Record) string  { return dispatchsvc.CallbackCommand(r) }
func CallbackEnvNames() []string                   { return dispatchsvc.CallbackEnvNames() }

const CallbackIntentHeavy = dispatchsvc.CallbackIntentHeavy
const CallbackIntentWait = dispatchsvc.CallbackIntentWait

type CallbackOutput = dispatchsvc.CallbackOutput
type CallbackRequest = dispatchsvc.CallbackRequest
type CancelCaller = dispatchsvc.CancelCaller

const CancelReasonLimit = dispatchsvc.CancelReasonLimit

type Cancelled = dispatchsvc.Cancelled
type CapabilityRow = dispatchsvc.CapabilityRow

func ChildGuide() string { return dispatchsvc.ChildGuide() }

const ChildGuideTopic = dispatchsvc.ChildGuideTopic

func ComposePolicy(base string, local string) (string, dispatchsvc.PolicyReading) {
	return dispatchsvc.ComposePolicy(base, local)
}
func ComposerReady(screen string, assistant session.Assistant) bool {
	return dispatchsvc.ComposerReady(screen, assistant)
}

type DispatchRequest = dispatchsvc.DispatchRequest
type Dispatched = dispatchsvc.Dispatched

const EffectCallbackStart = dispatchsvc.EffectCallbackStart
const EffectCallbackStop = dispatchsvc.EffectCallbackStop
const EffectHandoffReceipt = dispatchsvc.EffectHandoffReceipt

func FirstLine(r brokerstate.Record, language string) string {
	return dispatchsvc.FirstLine(r, language)
}

type GateDispatch = dispatchsvc.GateDispatch

func HandoffLine(path string) string { return dispatchsvc.HandoffLine(path) }

type HandoffRequest = dispatchsvc.HandoffRequest

func IsTaskSecret(v string) bool { return dispatchsvc.IsTaskSecret(v) }

type LeaseAnswer = dispatchsvc.LeaseAnswer
type LeaseOwner = dispatchsvc.LeaseOwner

const MaxAlsoWorkIDs = dispatchsvc.MaxAlsoWorkIDs
const MaxHandoffPackBytes = dispatchsvc.MaxHandoffPackBytes
const MaxHandoffPatchBytes = dispatchsvc.MaxHandoffPatchBytes
const MaxHandoffWorktrees = dispatchsvc.MaxHandoffWorktrees

type ModelAdmission = dispatchsvc.ModelAdmission

func NewUUID() string { return dispatchsvc.NewUUID() }

const PolicyBaseFile = dispatchsvc.PolicyBaseFile
const PolicyLimit = dispatchsvc.PolicyLimit
const PolicyLocalFile = dispatchsvc.PolicyLocalFile

func ProjectPolicy(dir string) (bool, error) { return dispatchsvc.ProjectPolicy(dir) }
func ReadPolicy(dir string) (base string, local string, src dispatchsvc.PolicySource) {
	return dispatchsvc.ReadPolicy(dir)
}
func RecordAudience(r brokerstate.Record) project.LaunchAudience {
	return dispatchsvc.RecordAudience(r)
}

const RespawnLimit = dispatchsvc.RespawnLimit

type Respawned = dispatchsvc.Respawned
type ScheduledDispatch = dispatchsvc.ScheduledDispatch
type ScheduledRun = dispatchsvc.ScheduledRun

const ScopeRootAssignments = dispatchsvc.ScopeRootAssignments

func ShippedPolicy() []byte { return dispatchsvc.ShippedPolicy() }

const SpawnFailureBriefingNotSubmitted = dispatchsvc.SpawnFailureBriefingNotSubmitted
const SpawnFailureCouldNotOpen = dispatchsvc.SpawnFailureCouldNotOpen
const SpawnFailureDialogUnanswered = dispatchsvc.SpawnFailureDialogUnanswered

func SpawnFailureReason(r *brokerstate.Record) string { return dispatchsvc.SpawnFailureReason(r) }

const SpawnFailureRestarted = dispatchsvc.SpawnFailureRestarted
const TaskKindCallback = dispatchsvc.TaskKindCallback

type WaitRequest = dispatchsvc.WaitRequest

const WaitsOpenLimit = dispatchsvc.WaitsOpenLimit

type Warning = dispatchsvc.Warning
