package orchestrator

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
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

type Assignment = brokerstate.Assignment

const AssignmentAccepted = brokerstate.AssignmentAccepted
const AssignmentAwaitingDialog = brokerstate.AssignmentAwaitingDialog
const AssignmentBriefed = brokerstate.AssignmentBriefed
const AssignmentFailed = brokerstate.AssignmentFailed
const AssignmentTerminalOpened = brokerstate.AssignmentTerminalOpened

type AssistantAuthority = brokerstate.AssistantAuthority
type AssistantAuthorityOptions = brokerstate.AssistantAuthorityOptions
type AssistantBridge = brokerstate.AssistantBridge
type AssistantBridgeFuncs = brokerstate.AssistantBridgeFuncs
type AssistantCurrent = brokerstate.AssistantCurrent
type AssistantOwner = brokerstate.AssistantOwner
type AssistantQuotaDecision = brokerstate.AssistantQuotaDecision
type AssistantQuotaSnapshot = brokerstate.AssistantQuotaSnapshot
type AssistantQuotaWindow = brokerstate.AssistantQuotaWindow
type AssistantReview = brokerstate.AssistantReview
type AssistantRootClosure = brokerstate.AssistantRootClosure
type AssistantRootDelivery = brokerstate.AssistantRootDelivery

type AssistantWorkSnapshot = brokerstate.AssistantWorkSnapshot

const AttemptLimit = brokerstate.AttemptLimit

type BotCaller = brokerstate.BotCaller
type BotLifecycleHost = brokerstate.BotLifecycleHost
type BotLifecycleHostFuncs = brokerstate.BotLifecycleHostFuncs
type BotRootCloseRefusal = brokerstate.BotRootCloseRefusal
type BotService = brokerstate.BotService

func BranchName(id string) string { return brokerstate.BranchName(id) }

type Briefing = brokerstate.Briefing
type BrokerStorePort = brokerstate.BrokerStorePort
type Callback = brokerstate.Callback

const CallbackCommandLimit = brokerstate.CallbackCommandLimit
const CallbackLogLimit = brokerstate.CallbackLogLimit
const CallbackRetentionDays = brokerstate.CallbackRetentionDays
const CallbackTailLimit = brokerstate.CallbackTailLimit

type Cancellation = brokerstate.Cancellation
type CapacityPush = brokerstate.CapacityPush

func CheckMilestoneSummary(data []byte) []brokerstate.MilestoneProblem {
	return brokerstate.CheckMilestoneSummary(data)
}
func ChildSessionName(taskID string) string { return brokerstate.ChildSessionName(taskID) }
func Choosing(screen string, assistant session.Assistant) bool {
	return brokerstate.Choosing(screen, assistant)
}

type Completion = brokerstate.Completion

const ComposerDraft = brokerstate.ComposerDraft
const ComposerEmpty = brokerstate.ComposerEmpty
const ComposerNone = brokerstate.ComposerNone
const ComposerQueued = brokerstate.ComposerQueued

type ComposerState = brokerstate.ComposerState

func Decode(raw json.RawMessage) (brokerstate.Record, error) { return brokerstate.Decode(raw) }

const EffectArchiveConversation = brokerstate.EffectArchiveConversation
const EffectAssistantRootClosed = brokerstate.EffectAssistantRootClosed
const EffectAssistantRootDelivered = brokerstate.EffectAssistantRootDelivered
const EffectAssistantRootReconciled = brokerstate.EffectAssistantRootReconciled
const EffectAssistantWorkCompleted = brokerstate.EffectAssistantWorkCompleted
const EffectAssistantWorkLanding = brokerstate.EffectAssistantWorkLanding
const EffectAssistantWorkWaiting = brokerstate.EffectAssistantWorkWaiting
const EffectCapacityPush = brokerstate.EffectCapacityPush
const EffectCloseChild = brokerstate.EffectCloseChild
const EffectDeadLetterPush = brokerstate.EffectDeadLetterPush
const EffectFanoutCompletedPush = brokerstate.EffectFanoutCompletedPush
const EffectHumanInterventionPush = brokerstate.EffectHumanInterventionPush
const EffectMessage = brokerstate.EffectMessage
const EffectPauseDelivery = brokerstate.EffectPauseDelivery
const EffectPlanReviewDocument = brokerstate.EffectPlanReviewDocument
const EffectSessionDeliveryPush = brokerstate.EffectSessionDeliveryPush
const EffectWaitDelivery = brokerstate.EffectWaitDelivery
const EffectWaitingPush = brokerstate.EffectWaitingPush
const EffectWorkItemCompletedPush = brokerstate.EffectWorkItemCompletedPush
const EffectWorktree = brokerstate.EffectWorktree

var ErrEffectInsideWrite = brokerstate.ErrEffectInsideWrite

type ErrOwedIncomplete = brokerstate.ErrOwedIncomplete
type GateOrigin = brokerstate.GateOrigin
type GateScratch = brokerstate.GateScratch
type GitPort = brokerstate.GitPort
type Graph = brokerstate.Graph

type GraphNode = brokerstate.GraphNode
type GraphNodeView = brokerstate.GraphNodeView
type GraphView = brokerstate.GraphView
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

func HostContext(ctx context.Context) context.Context { return brokerstate.HostContext(ctx) }

type HumanInterventionPush = brokerstate.HumanInterventionPush
type Inventory = brokerstate.Inventory

func InventoryPayload(inv brokerstate.Inventory) map[string]any {
	return brokerstate.InventoryPayload(inv)
}
func IsTaskID(v string) bool      { return brokerstate.IsTaskID(v) }
func IsUnreadable(err error) bool { return brokerstate.IsUnreadable(err) }

const IsolationNone = brokerstate.IsolationNone
const IsolationWorktree = brokerstate.IsolationWorktree

type Landing = brokerstate.Landing

const LandingAbandoned = brokerstate.LandingAbandoned
const LandingIncorporated = brokerstate.LandingIncorporated
const LandingLanded = brokerstate.LandingLanded
const LandingNothingToLand = brokerstate.LandingNothingToLand
const LandingPending = brokerstate.LandingPending

type LandingRequest = brokerstate.LandingRequest
type LandingSettlement = brokerstate.LandingSettlement
type LandingState = brokerstate.LandingState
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

func MilestoneHandoffLine(dir string) string { return brokerstate.MilestoneHandoffLine(dir) }

type MilestoneProblem = brokerstate.MilestoneProblem

var MilestoneSections = brokerstate.MilestoneSections

const MilestoneSummaryLimit = brokerstate.MilestoneSummaryLimit

func NewSecret() string { return brokerstate.NewSecret() }

type Notice = brokerstate.Notice

const NoticeAcknowledged = brokerstate.NoticeAcknowledged
const NoticeDeadLetter = brokerstate.NoticeDeadLetter
const NoticeDelivered = brokerstate.NoticeDelivered

type NoticeError = brokerstate.NoticeError

const NoticePending = brokerstate.NoticePending

type NoticeState = brokerstate.NoticeState

type NotificationPort = brokerstate.NotificationPort
type NotificationPortFuncs = brokerstate.NotificationPortFuncs
type Obligation = brokerstate.Obligation

const ObligationLive = brokerstate.ObligationLive
const ObligationOrphaned = brokerstate.ObligationOrphaned
const ObligationUnknown = brokerstate.ObligationUnknown

type OutboxService = brokerstate.OutboxService
type OutboxStorePort = brokerstate.OutboxStorePort
type OwnedChild = brokerstate.OwnedChild
type OwnedChildOp = brokerstate.OwnedChildOp

const OwnedChildOpCloseChild = brokerstate.OwnedChildOpCloseChild
const OwnedChildOpOpenChild = brokerstate.OwnedChildOpOpenChild
const OwnedChildOpOpenSession = brokerstate.OwnedChildOpOpenSession
const OwnedChildOpOpenSessionFor = brokerstate.OwnedChildOpOpenSessionFor

type OwnedChildPort = brokerstate.OwnedChildPort
type OwnedChildPortFuncs = brokerstate.OwnedChildPortFuncs
type Prepare = brokerstate.Prepare
type ProcessPort = brokerstate.ProcessPort
type ProcessPortFuncs = brokerstate.ProcessPortFuncs

const Protocol = brokerstate.Protocol

type Pulse = brokerstate.Pulse
type PushDestination = brokerstate.PushDestination

func ReadComposer(screen string, assistant session.Assistant) brokerstate.ComposerState {
	return brokerstate.ReadComposer(screen, assistant)
}

type ReclaimDecision = brokerstate.ReclaimDecision

const ReclaimGraceDefault = brokerstate.ReclaimGraceDefault
const ReclaimKept = brokerstate.ReclaimKept
const ReclaimPreserved = brokerstate.ReclaimPreserved
const ReclaimRemoved = brokerstate.ReclaimRemoved

type ReclaimReport = brokerstate.ReclaimReport

const ReclaimTaskArtifacts = brokerstate.ReclaimTaskArtifacts
const ReclaimTaskDir = brokerstate.ReclaimTaskDir
const ReclaimWorktree = brokerstate.ReclaimWorktree
const ReclaimWouldPreserve = brokerstate.ReclaimWouldPreserve
const ReclaimWouldRemove = brokerstate.ReclaimWouldRemove

type Record = brokerstate.Record
type Refusal = brokerstate.Refusal
type Relayed = brokerstate.Relayed

var Remedies = beatsvc.Remedies

type Remedy = beatsvc.Remedy

func RemedyFor(code string, known map[string]any) (beatsvc.Remedy, bool) {
	return beatsvc.RemedyFor(code, known)
}

const ReminderKind = brokerstate.ReminderKind

func RepoSlug(repo string) string { return brokerstate.RepoSlug(repo) }

const ResourceCompile = brokerstate.ResourceCompile

type ResourceFSPort = brokerstate.ResourceFSPort

const ResourceLanding = brokerstate.ResourceLanding

func ResourceOwnerScope() taskresources.Scope { return brokerstate.ResourceOwnerScope() }

const ResourceRestart = brokerstate.ResourceRestart

type ResourceService = brokerstate.ResourceService

func RetryDelay(attempts int) time.Duration { return brokerstate.RetryDelay(attempts) }

type RootAssignment = brokerstate.RootAssignment

const RootAssignmentCacheRetentionSecondsLimit = brokerstate.RootAssignmentCacheRetentionSecondsLimit

type RootAssignmentClosure = brokerstate.RootAssignmentClosure
type RootAssignmentRequest = brokerstate.RootAssignmentRequest
type RootBotOwner = brokerstate.RootBotOwner
type RootCleanupEligibility = brokerstate.RootCleanupEligibility
type RootRef = brokerstate.RootRef
type RootReminder = brokerstate.RootReminder

const RootWorktreeRetentionSecondsLimit = brokerstate.RootWorktreeRetentionSecondsLimit

var ScanStorageBreakdown = brokerstate.ScanStorageBreakdown

type SessionObserverPortFuncs = brokerstate.SessionObserverPortFuncs
type SettingsPolicyPortFuncs = brokerstate.SettingsPolicyPortFuncs

func SettleState(status string) brokerstate.State { return brokerstate.SettleState(status) }

const SettlementCarried = brokerstate.SettlementCarried
const SettlementEmpty = brokerstate.SettlementEmpty
const SettlementUnreadable = brokerstate.SettlementUnreadable

func ShowCommand(id string, noticeID string) string { return brokerstate.ShowCommand(id, noticeID) }

type SquadPortFuncs = brokerstate.SquadPortFuncs

const StageAcknowledged = brokerstate.StageAcknowledged
const StageDelivered = brokerstate.StageDelivered
const StageObserved = brokerstate.StageObserved

func StashReboundIn(keybindings []byte) bool { return beatsvc.StashReboundIn(keybindings) }
func StashShown(screen string) bool          { return beatsvc.StashShown(screen) }

type State = brokerstate.State

const StateBriefed = brokerstate.StateBriefed
const StateCancelled = brokerstate.StateCancelled
const StateFailure = brokerstate.StateFailure
const StateQueued = brokerstate.StateQueued
const StateSpawnFailed = brokerstate.StateSpawnFailed
const StateSpawning = brokerstate.StateSpawning
const StateSuccess = brokerstate.StateSuccess
const StateTimeout = brokerstate.StateTimeout
const StateUnreadable = brokerstate.StateUnreadable

func StorageBreakdownCategoryCount() int { return brokerstate.StorageBreakdownCategoryCount() }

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

type TaskWindow = brokerstate.TaskWindow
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

type Unreadable = brokerstate.Unreadable
type WaitingPush = brokerstate.WaitingPush

const WhyArtifactRetention = brokerstate.WhyArtifactRetention
const WhyCallbackFiles = brokerstate.WhyCallbackFiles
const WhyChanged = brokerstate.WhyChanged
const WhyCommittedOnBranch = brokerstate.WhyCommittedOnBranch
const WhyEmpty = brokerstate.WhyEmpty
const WhyEndUnknown = brokerstate.WhyEndUnknown
const WhyFiltered = brokerstate.WhyFiltered
const WhyGrace = brokerstate.WhyGrace
const WhyLanded = brokerstate.WhyLanded
const WhyLandingUnsettled = brokerstate.WhyLandingUnsettled
const WhyLive = brokerstate.WhyLive
const WhyNested = brokerstate.WhyNested
const WhyOutputsUnverified = brokerstate.WhyOutputsUnverified
const WhyOwnerPresent = brokerstate.WhyOwnerPresent
const WhyOwnerUnknown = brokerstate.WhyOwnerUnknown
const WhyPathNotOwned = brokerstate.WhyPathNotOwned
const WhyPinned = brokerstate.WhyPinned
const WhyPreserveFail = brokerstate.WhyPreserveFail
const WhyPreserved = brokerstate.WhyPreserved
const WhyReclaimDeadline = brokerstate.WhyReclaimDeadline
const WhyRemoveFailed = brokerstate.WhyRemoveFailed
const WhyUnreadable = brokerstate.WhyUnreadable
const WhyUnrecorded = brokerstate.WhyUnrecorded
const WhyWorkScratch = brokerstate.WhyWorkScratch

type WorkCloseBlocked = brokerstate.WorkCloseBlocked
type WorkItemCompletedPush = brokerstate.WorkItemCompletedPush
type WorkerReminder = brokerstate.WorkerReminder
type WorkerReminders = brokerstate.WorkerReminders
type Worktree = brokerstate.Worktree

const AcceptSecretEnv = dispatchsvc.AcceptSecretEnv

func AssignmentBrief(id string, a brokerstate.Assignment, persona string, personaFile string, language ...string) string {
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
