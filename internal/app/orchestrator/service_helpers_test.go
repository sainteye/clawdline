package orchestrator

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
)

const assistantWorkStalled = beatsvc.AssistantWorkStalled
const briefEnterLimit = beatsvc.BriefEnterLimit
const briefHeldGraceSecondsLimit = beatsvc.BriefHeldGraceSecondsLimit

var deliveryEvidence = beatsvc.DeliveryEvidence
var errRootDeliveryPending = beatsvc.ErrRootDeliveryPending
var generation = beatsvc.Generation

const itermCloseQuiet = beatsvc.ItermCloseQuiet

var landingAdvice = beatsvc.LandingAdvice

const landingDetectLimit = beatsvc.LandingDetectLimit
const landingDetectNote = beatsvc.LandingDetectNote

const lingerGiveUp = beatsvc.LingerGiveUp
const lingerGone = beatsvc.LingerGone

type lingerMemory = beatsvc.LingerMemory

var lingerStepFor = beatsvc.LingerStepFor

type lingerWatch = beatsvc.LingerWatch

const maxChoosingHold = beatsvc.MaxChoosingHold
const maxNoticeHold = beatsvc.MaxNoticeHold

type noticeBody = beatsvc.NoticeBody

const noticeHoldStep = beatsvc.NoticeHoldStep

var pauseDelivery = beatsvc.PauseDelivery
var pauseState = beatsvc.PauseState
var pauseWire = beatsvc.PauseWire

const presenceFresh = beatsvc.PresenceFresh
const reclaimSweepLimit = beatsvc.ReclaimSweepLimit

var spawnVerdict = beatsvc.SpawnVerdict
var stallCandidate = beatsvc.StallCandidate

const stallFactor = beatsvc.StallFactor
const stallIdleLimit = beatsvc.StallIdleLimit

var tabEndStates = beatsvc.TabEndStates
var tabPolicyOf = beatsvc.TabPolicyOf
var unverified = beatsvc.Unverified
var unverifiedRaw = beatsvc.UnverifiedRaw
var admitGraph = brokerstate.AdmitGraph
var artifactRetention = brokerstate.ArtifactRetention
var assistantFailure = brokerstate.AssistantFailure

const assistantReviewCancelled = brokerstate.AssistantReviewCancelled
const assistantReviewClosed = brokerstate.AssistantReviewClosed
const assistantReviewSessionEnded = brokerstate.AssistantReviewSessionEnded
const assistantReviewTimeout = brokerstate.AssistantReviewTimeout

var briefingStages = brokerstate.BriefingStages

type callbackFiles = brokerstate.CallbackFiles

var callbackGroupPresence = brokerstate.CallbackGroupPresence

const closeTabAlways = brokerstate.CloseTabAlways
const closeTabNever = brokerstate.CloseTabNever
const closeTabOnSuccess = brokerstate.CloseTabOnSuccess
const compileKey = brokerstate.CompileKey

type completionPush = brokerstate.CompletionPush

var decodeHandoff = brokerstate.DecodeHandoff

const deferredEffectRetryLimit = brokerstate.DeferredEffectRetryLimit

var dirExists = brokerstate.DirExists
var displayLanguage = brokerstate.DisplayLanguage

type effectResult = brokerstate.EffectResult

var errAlreadyTerminal = brokerstate.ErrAlreadyTerminal
var errNoticeOutsideLedger = brokerstate.ErrNoticeOutsideLedger
var errNotificationPortUnavailable = brokerstate.ErrNotificationPortUnavailable
var errOwnedChildPortUnavailable = brokerstate.ErrOwnedChildPortUnavailable
var errProcessPortUnavailable = brokerstate.ErrProcessPortUnavailable
var errSessionObserverUnavailable = brokerstate.ErrSessionObserverUnavailable
var errSquadPortUnavailable = brokerstate.ErrSquadPortUnavailable
var errTerminalPortUnavailable = brokerstate.ErrTerminalPortUnavailable
var errUnchanged = brokerstate.ErrUnchanged
var fence = brokerstate.Fence
var holdChoosing = brokerstate.HoldChoosing
var holdComposer = brokerstate.HoldComposer
var isNotFound = brokerstate.IsNotFound
var isStatusBar = brokerstate.IsStatusBar

const landingEmptyNote = brokerstate.LandingEmptyNote
const landingUnopenedNote = brokerstate.LandingUnopenedNote
const leaseRetry = brokerstate.LeaseRetry
const localCredentialPrefix = brokerstate.LocalCredentialPrefix

var lockHeld = brokerstate.LockHeld
var makeTreeOwnerWritable = brokerstate.MakeTreeOwnerWritable

const maxAckWait = brokerstate.MaxAckWait

type messageEffect = brokerstate.MessageEffect

var nativeNoticeTarget = brokerstate.NativeNoticeTarget

const notifyHourLimit = brokerstate.NotifyHourLimit

type openedSession = brokerstate.OpenedSession

var ownedPath = brokerstate.OwnedPath

const progressLimit = brokerstate.ProgressLimit

type reading = brokerstate.Reading

const readyLimit = brokerstate.ReadyLimit
const reclaimRemoving = brokerstate.ReclaimRemoving

var removeOwned = brokerstate.RemoveOwned
var renderMilestoneObligations = brokerstate.RenderMilestoneObligations
var resourceTask = brokerstate.ResourceTask
var settlementNote = brokerstate.SettlementNote
var shortCommit = brokerstate.ShortCommit
var startCallbackProcess = brokerstate.StartCallbackProcess
var stopGroup = brokerstate.StopGroup

const summaryLimit = brokerstate.SummaryLimit

var supportPermissionArgs = brokerstate.SupportPermissionArgs
var tabPolicy = brokerstate.TabPolicy
var taskFacts = brokerstate.TaskFacts
var taskRoot = brokerstate.TaskRoot

const todoPageLimit = brokerstate.TodoPageLimit
const unattendedPending = brokerstate.UnattendedPending
const unattendedStarted = brokerstate.UnattendedStarted

var unfence = brokerstate.Unfence
var validateGateGoCache = brokerstate.ValidateGateGoCache

const waiterSilence = brokerstate.WaiterSilence

var admitPersona = dispatchsvc.AdmitPersona
var admitReasoningEffort = dispatchsvc.AdmitReasoningEffort
var admitRoot = dispatchsvc.AdmitRoot
var assignmentDigest = dispatchsvc.AssignmentDigest
var attempted = dispatchsvc.Attempted
var callbackVerdict = dispatchsvc.CallbackVerdict

const cancelKeyLimit = dispatchsvc.CancelKeyLimit

type childPlan = dispatchsvc.ChildPlan

var childrenOf = dispatchsvc.ChildrenOf

const dialogLeftVerdict = dispatchsvc.DialogLeftVerdict
const dialogLostVerdict = dispatchsvc.DialogLostVerdict

var digestGate = dispatchsvc.DigestGate

type draft = dispatchsvc.Draft

var envPrefix = dispatchsvc.EnvPrefix
var errCallbackSettled = dispatchsvc.ErrCallbackSettled
var errShowingDialog = dispatchsvc.ErrShowingDialog
var macOSWorktreeGitPaths = dispatchsvc.MacOSWorktreeGitPaths
var normaliseWait = dispatchsvc.NormaliseWait
var permissionArgs = dispatchsvc.PermissionArgs
var quotaWarnings = dispatchsvc.QuotaWarnings

const rootDialogClosedFailure = dispatchsvc.RootDialogClosedFailure

var scheduleOf = dispatchsvc.ScheduleOf
var shellCommand = dispatchsvc.ShellCommand
var shellCommandWithExecutable = dispatchsvc.ShellCommandWithExecutable
var worktreeGitdir = dispatchsvc.WorktreeGitdir
