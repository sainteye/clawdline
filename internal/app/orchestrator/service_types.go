package orchestrator

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/project"
	"github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type BeatReport = beatsvc.BeatReport

func CarriedByHand(id string) string { return beatsvc.CarriedByHand(id) }

const DoCoordinate = beatsvc.DoCoordinate
const DoDispose = beatsvc.DoDispose
const DoInspect = beatsvc.DoInspect
const DoLandOrAbandon = beatsvc.DoLandOrAbandon
const DoNothingToLand = beatsvc.DoNothingToLand

var ErrReclaimRunning = beatsvc.ErrReclaimRunning

type Executor = beatsvc.Executor

const ExecutorMissing = beatsvc.ExecutorMissing
const ExecutorNotSeen = beatsvc.ExecutorNotSeen
const ExecutorObserved = beatsvc.ExecutorObserved
const ExecutorUnknown = beatsvc.ExecutorUnknown

type InventoryRow = beatsvc.InventoryRow

const InventorySchema = beatsvc.InventorySchema

type InventoryTiming = beatsvc.InventoryTiming

func LandCommand(id string, state brokerstate.LandingState) string {
	return beatsvc.LandCommand(id, state)
}

type LandingDetection = beatsvc.LandingDetection
type LandingOwnership = beatsvc.LandingOwnership

func LandingOwnershipOf(r brokerstate.Record, rd beatsvc.LandingReading) beatsvc.LandingOwnership {
	return beatsvc.LandingOwnershipOf(r, rd)
}

type LandingReading = beatsvc.LandingReading
type LandingSession = beatsvc.LandingSession

const LingerDefault = beatsvc.LingerDefault
const LingerReasonPersonMessage = beatsvc.LingerReasonPersonMessage
const MergedBranchRetentionSecondsLimit = beatsvc.MergedBranchRetentionSecondsLimit

func NoticeKind(r brokerstate.Record) string { return beatsvc.NoticeKind(r) }

type Observations = beatsvc.Observations

const OpeningStuckSecondsLimit = beatsvc.OpeningStuckSecondsLimit
const OwnershipNotObserved = beatsvc.OwnershipNotObserved
const OwnershipObservedOther = beatsvc.OwnershipObservedOther
const OwnershipObservedReady = beatsvc.OwnershipObservedReady
const OwnershipObservedWorking = beatsvc.OwnershipObservedWorking
const OwnershipTaskStillLive = beatsvc.OwnershipTaskStillLive
const OwnershipUnknown = beatsvc.OwnershipUnknown

type PanicTrace = beatsvc.PanicTrace

func ParseClaims(raw string) []string { return beatsvc.ParseClaims(raw) }

type PauseRequest = beatsvc.PauseRequest
type PauseView = beatsvc.PauseView
type PendingLanding = beatsvc.PendingLanding

func PreservationBranch(taskID string) string            { return beatsvc.PreservationBranch(taskID) }
func ProcessTableReadStatus() (active int, stalled bool) { return beatsvc.ProcessTableReadStatus() }

const ReasonHandoffOpenTimeout = beatsvc.ReasonHandoffOpenTimeout
const ReasonTerminalOpenTimeout = beatsvc.ReasonTerminalOpenTimeout
const ReclaimTaskBranch = beatsvc.ReclaimTaskBranch

func ReminderWire(r brokerstate.Record) (string, error) { return beatsvc.ReminderWire(r) }

const SeenByLanding = beatsvc.SeenByLanding
const SeenByProposal = beatsvc.SeenByProposal
const SeenInTranscript = beatsvc.SeenInTranscript

type TabEnd = beatsvc.TabEnd

func TabPlanSentence(p brokerstate.TabPlan) string { return beatsvc.TabPlanSentence(p) }

type TabPolicy = beatsvc.TabPolicy

const TabSettingAssistantReview = beatsvc.TabSettingAssistantReview
const TabSettingCloseTab = beatsvc.TabSettingCloseTab
const TabSettingLinger = beatsvc.TabSettingLinger

func Unverifiable(l *brokerstate.Landing) bool { return beatsvc.Unverifiable(l) }

const UnverifiedAlreadyCarried = beatsvc.UnverifiedAlreadyCarried
const UnverifiedBase = beatsvc.UnverifiedBase
const UnverifiedCarrierCommit = beatsvc.UnverifiedCarrierCommit
const UnverifiedCarrierLanded = beatsvc.UnverifiedCarrierLanded
const UnverifiedCarrierMissing = beatsvc.UnverifiedCarrierMissing
const UnverifiedCarrierRepo = beatsvc.UnverifiedCarrierRepo
const UnverifiedCarrierRequired = beatsvc.UnverifiedCarrierRequired
const UnverifiedCarrierSelf = beatsvc.UnverifiedCarrierSelf
const UnverifiedCarrierTarget = beatsvc.UnverifiedCarrierTarget
const UnverifiedCommit = beatsvc.UnverifiedCommit
const UnverifiedDelivery = beatsvc.UnverifiedDelivery
const UnverifiedNotCarried = beatsvc.UnverifiedNotCarried
const UnverifiedNotOn = beatsvc.UnverifiedNotOn
const UnverifiedNothing = beatsvc.UnverifiedNothing
const UnverifiedPredates = beatsvc.UnverifiedPredates
const UnverifiedReverted = beatsvc.UnverifiedReverted
const UnverifiedTarget = beatsvc.UnverifiedTarget

type Visibility = beatsvc.Visibility

const VisibilityLive = beatsvc.VisibilityLive
const VisibilitySettled = beatsvc.VisibilitySettled
const VisibilityUnlanded = beatsvc.VisibilityUnlanded
const VisibilityUnmerged = beatsvc.VisibilityUnmerged
const VisibilityUnreadable = beatsvc.VisibilityUnreadable
const WhyBranchChanged = beatsvc.WhyBranchChanged
const WhyBranchCheckedOut = beatsvc.WhyBranchCheckedOut
const WhyBranchEmpty = beatsvc.WhyBranchEmpty
const WhyBranchNotAncestor = beatsvc.WhyBranchNotAncestor
const WhyCarriedByLanding = beatsvc.WhyCarriedByLanding
const WhyMergedBranch = beatsvc.WhyMergedBranch
const WhyMergedClean = beatsvc.WhyMergedClean
const WhyOrphanedCheck = beatsvc.WhyOrphanedCheck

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

func AssistantWorkRefused(code projectassistant.ErrorCode) bool {
	return brokerstate.AssistantWorkRefused(code)
}

type AssistantWorkSnapshot = brokerstate.AssistantWorkSnapshot

const AttemptLimit = brokerstate.AttemptLimit

type BotCaller = brokerstate.BotCaller
type BotLifecycleHost = brokerstate.BotLifecycleHost
type BotLifecycleHostFuncs = brokerstate.BotLifecycleHostFuncs
type BotRootCloseRefusal = brokerstate.BotRootCloseRefusal
type BotService = brokerstate.BotService

func BranchName(id string) string { return brokerstate.BranchName(id) }

type Briefing = brokerstate.Briefing
type BrokerCoordinationRepository = brokerstate.BrokerCoordinationRepository
type BrokerEventRepository = brokerstate.BrokerEventRepository
type BrokerNoticeRepository = brokerstate.BrokerNoticeRepository
type BrokerOutboxRepository = brokerstate.BrokerOutboxRepository
type BrokerReceiptRepository = brokerstate.BrokerReceiptRepository
type BrokerStorePort = brokerstate.BrokerStorePort
type BrokerTaskRepository = brokerstate.BrokerTaskRepository
type BrokerTodoRepository = brokerstate.BrokerTodoRepository
type BrokerWorkBoardRepository = brokerstate.BrokerWorkBoardRepository
type BrokerWorkItemRepository = brokerstate.BrokerWorkItemRepository
type BrokerWorkflowRepository = brokerstate.BrokerWorkflowRepository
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

const CompletionNoticeVersion = brokerstate.CompletionNoticeVersion
const ComposerDraft = brokerstate.ComposerDraft
const ComposerEmpty = brokerstate.ComposerEmpty
const ComposerNone = brokerstate.ComposerNone
const ComposerQueued = brokerstate.ComposerQueued
const ComposerStashed = beatsvc.ComposerStashed

type ComposerState = brokerstate.ComposerState

const ComposerSuggestion = beatsvc.ComposerSuggestion

func Decode(raw json.RawMessage) (brokerstate.Record, error) { return brokerstate.Decode(raw) }

const DefaultScreenReadEvery = brokerstate.DefaultScreenReadEvery

var DigestExcluded = brokerstate.DigestExcluded
var DigestSealed = brokerstate.DigestSealed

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

var GraphKinds = brokerstate.GraphKinds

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

type HandoffSweepReport = brokerstate.HandoffSweepReport
type HandoverRepository = brokerstate.HandoverRepository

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
type LeaseWaiter = brokerstate.LeaseWaiter

const LeaseWorktree = brokerstate.LeaseWorktree

type LedgerReadStorePort = brokerstate.LedgerReadStorePort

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
const NoticeProtocol = brokerstate.NoticeProtocol

type NoticeState = brokerstate.NoticeState

const NoticeVersion = brokerstate.NoticeVersion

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
type ProjectsPort = brokerstate.ProjectsPort

const Protocol = brokerstate.Protocol

type Pulse = brokerstate.Pulse
type PushDestination = brokerstate.PushDestination

func ReadComposer(screen string, assistant session.Assistant) brokerstate.ComposerState {
	return brokerstate.ReadComposer(screen, assistant)
}

const ReclaimCallbackFiles = brokerstate.ReclaimCallbackFiles

type ReclaimDecision = brokerstate.ReclaimDecision

const ReclaimGraceDefault = brokerstate.ReclaimGraceDefault
const ReclaimKept = brokerstate.ReclaimKept
const ReclaimPreserved = brokerstate.ReclaimPreserved
const ReclaimRemoved = brokerstate.ReclaimRemoved

type ReclaimReport = brokerstate.ReclaimReport

const ReclaimRootAssignmentCache = brokerstate.ReclaimRootAssignmentCache
const ReclaimRootWorktree = brokerstate.ReclaimRootWorktree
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

type RemedyRoute = beatsvc.RemedyRoute

const ReminderKind = brokerstate.ReminderKind

func RepoSlug(repo string) string { return brokerstate.RepoSlug(repo) }

const ResourceCompile = brokerstate.ResourceCompile

type ResourceFSPort = brokerstate.ResourceFSPort

const ResourceLanding = brokerstate.ResourceLanding

func ResourceOwnerScope() taskresources.Scope { return brokerstate.ResourceOwnerScope() }

type ResourceRepository = brokerstate.ResourceRepository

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
var ScanStorageBreakdownWithCategoryTimeout = brokerstate.ScanStorageBreakdownWithCategoryTimeout

func SecretMatches(storedHash string, presented string) bool {
	return brokerstate.SecretMatches(storedHash, presented)
}

type SessionBoardRepository = brokerstate.SessionBoardRepository
type SessionObserverPort = brokerstate.SessionObserverPort
type SessionObserverPortFuncs = brokerstate.SessionObserverPortFuncs
type SessionPauseRepository = brokerstate.SessionPauseRepository
type SettingsPolicyPort = brokerstate.SettingsPolicyPort
type SettingsPolicyPortFuncs = brokerstate.SettingsPolicyPortFuncs

func SettleState(status string) brokerstate.State { return brokerstate.SettleState(status) }

const SettlementCarried = brokerstate.SettlementCarried
const SettlementEmpty = brokerstate.SettlementEmpty
const SettlementUnreadable = brokerstate.SettlementUnreadable

func ShowCommand(id string, noticeID string) string { return brokerstate.ShowCommand(id, noticeID) }

type SquadLaunchRepository = brokerstate.SquadLaunchRepository
type SquadPort = brokerstate.SquadPort
type SquadPortFuncs = brokerstate.SquadPortFuncs

const StageAccepted = brokerstate.StageAccepted
const StageAcknowledged = brokerstate.StageAcknowledged
const StageDelivered = brokerstate.StageDelivered
const StageExecuted = brokerstate.StageExecuted
const StageObserved = brokerstate.StageObserved
const StageUnknown = brokerstate.StageUnknown

type Stall = brokerstate.Stall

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

const TabRuleAssistantReview = brokerstate.TabRuleAssistantReview
const TabRuleCancelled = brokerstate.TabRuleCancelled
const TabRuleLinger = brokerstate.TabRuleLinger
const TabRuleLingerOff = brokerstate.TabRuleLingerOff
const TabRuleOwnedTimeout = brokerstate.TabRuleOwnedTimeout
const TabRuleScheduleAlways = brokerstate.TabRuleScheduleAlways
const TabRuleScheduleNever = brokerstate.TabRuleScheduleNever
const TabRuleScheduleOnSuccess = brokerstate.TabRuleScheduleOnSuccess
const TabRuleSpawnFailed = brokerstate.TabRuleSpawnFailed
const TabRuleUnfinished = brokerstate.TabRuleUnfinished

type TaskDirPort = brokerstate.TaskDirPort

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
type TodoView = brokerstate.TodoView

const TodosAll = brokerstate.TodosAll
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
const WhyRootAssignmentCacheIdle = brokerstate.WhyRootAssignmentCacheIdle
const WhyRootWorktreeIdle = brokerstate.WhyRootWorktreeIdle
const WhyUnreadable = brokerstate.WhyUnreadable
const WhyUnrecorded = brokerstate.WhyUnrecorded
const WhyWorkScratch = brokerstate.WhyWorkScratch

type WorkCloseBlocked = brokerstate.WorkCloseBlocked
type WorkItemCompletedPush = brokerstate.WorkItemCompletedPush
type WorkPreservation = brokerstate.WorkPreservation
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

func CapabilityRows(caps ports.Capabilities) []dispatchsvc.CapabilityRow {
	return dispatchsvc.CapabilityRows(caps)
}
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

func HandoffSection(path string, err error) string { return dispatchsvc.HandoffSection(path, err) }
func IsTaskSecret(v string) bool                   { return dispatchsvc.IsTaskSecret(v) }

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

type PolicyReading = dispatchsvc.PolicyReading
type PolicySource = dispatchsvc.PolicySource

func ProjectPolicy(dir string) (bool, error) { return dispatchsvc.ProjectPolicy(dir) }
func ReadPolicy(dir string) (base string, local string, src dispatchsvc.PolicySource) {
	return dispatchsvc.ReadPolicy(dir)
}
func RecordAudience(r brokerstate.Record) project.LaunchAudience {
	return dispatchsvc.RecordAudience(r)
}

const RespawnLimit = dispatchsvc.RespawnLimit

type RespawnOrigin = dispatchsvc.RespawnOrigin
type Respawned = dispatchsvc.Respawned
type ScheduleOrigin = dispatchsvc.ScheduleOrigin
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

func ValidAutoCompactWindow(n int64) bool { return dispatchsvc.ValidAutoCompactWindow(n) }

type WaitOutcome = dispatchsvc.WaitOutcome
type WaitRequest = dispatchsvc.WaitRequest

const WaitsOpenLimit = dispatchsvc.WaitsOpenLimit

type Warning = dispatchsvc.Warning
