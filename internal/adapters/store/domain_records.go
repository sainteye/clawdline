package store

import (
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/schedulestore"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
)

const AntigravityProjectConsentLimit = usagestore.AntigravityProjectConsentLimit

const AntigravityConsentRootBytesLimit = usagestore.AntigravityConsentRootBytesLimit

const AntigravityConsentIdentityBytesLimit = usagestore.AntigravityConsentIdentityBytesLimit

type AntigravityConsentPhase = usagestore.AntigravityConsentPhase

const AntigravityConsentAbsent = usagestore.AntigravityConsentAbsent

const AntigravityConsentPreparing = usagestore.AntigravityConsentPreparing

const AntigravityConsentActive = usagestore.AntigravityConsentActive

const AntigravityConsentDisabled = usagestore.AntigravityConsentDisabled

type AntigravityConsentAction = usagestore.AntigravityConsentAction

const AntigravityConsentPrepare = usagestore.AntigravityConsentPrepare

const AntigravityConsentActivate = usagestore.AntigravityConsentActivate

const AntigravityConsentDisable = usagestore.AntigravityConsentDisable

type AntigravityConsentError = usagestore.AntigravityConsentError

const AntigravityConsentInvalid = usagestore.AntigravityConsentInvalid

const AntigravityConsentVersionConflict = usagestore.AntigravityConsentVersionConflict

const AntigravityConsentPhaseConflict = usagestore.AntigravityConsentPhaseConflict

const AntigravityConsentDigestConflict = usagestore.AntigravityConsentDigestConflict

const AntigravityConsentOperationConflict = usagestore.AntigravityConsentOperationConflict

const AntigravityConsentKeyConflict = usagestore.AntigravityConsentKeyConflict

const AntigravityConsentReceiptExpired = usagestore.AntigravityConsentReceiptExpired

const AntigravityConsentBusy = usagestore.AntigravityConsentBusy

const AntigravityConsentUnreadable = usagestore.AntigravityConsentUnreadable

const AntigravityConsentWriteFailed = usagestore.AntigravityConsentWriteFailed

const AntigravityConsentCapacity = usagestore.AntigravityConsentCapacity

type AntigravityProjectConsent = usagestore.AntigravityProjectConsent

type AntigravityConsentCommand = usagestore.AntigravityConsentCommand

const BotProcessPruneBatchLimit = usagestore.BotProcessPruneBatchLimit

const BotProcessVacuumFreeLimit = usagestore.BotProcessVacuumFreeLimit

const BotProcessOpenBudgetLimit = usagestore.BotProcessOpenBudgetLimit

type BotProcessCleanup = usagestore.BotProcessCleanup

type GoCache = usagestore.GoCache

var ErrNoOps = usagestore.ErrNoOps

var ErrOpsFull = usagestore.ErrOpsFull

const SnippetTotalLimit = usagestore.SnippetTotalLimit

const SnippetScopeLimit = usagestore.SnippetScopeLimit

var SnippetRateLimited = usagestore.SnippetRateLimited

var ErrResourceConflict = usagestore.ErrResourceConflict

const TextInstructions = usagestore.TextInstructions

const TextSummary = usagestore.TextSummary

type ToolLibrary = usagestore.ToolLibrary

var ErrToolLibraryVersion = usagestore.ErrToolLibraryVersion

var ErrToolLibraryFull = usagestore.ErrToolLibraryFull

const UsageTranscriptMissing = usagestore.UsageTranscriptMissing

const UsageTranscriptUnreadable = usagestore.UsageTranscriptUnreadable

const UsageNotYetRead = usagestore.UsageNotYetRead

type UsageRow = usagestore.UsageRow

type UsageTaskRef = usagestore.UsageTaskRef

const UsageDailyRowLimit = usagestore.UsageDailyRowLimit

const UsageOverviewTaskLimit = usagestore.UsageOverviewTaskLimit

type UsageDailyRow = usagestore.UsageDailyRow

type UsageOverviewTask = usagestore.UsageOverviewTask

type BrokerRow = ledger.BrokerRow

var ErrNoTask = ledger.ErrNoTask

const EffectPending = ledger.EffectPending

const EffectStarted = ledger.EffectStarted

const EffectDone = ledger.EffectDone

const EffectFailed = ledger.EffectFailed

const EffectUnknown = ledger.EffectUnknown

type Effect = ledger.Effect

type ReceiptAnswer = ledger.ReceiptAnswer

const ReceiptLimit = ledger.ReceiptLimit

const ReceiptWindow = ledger.ReceiptWindow

type ReceiptKey = ledger.ReceiptKey

type Event = ledger.Event

var ErrNoTodo = ledger.ErrNoTodo

type TodoRow = ledger.TodoRow

var ErrNoWork = ledger.ErrNoWork

type WorkMove = ledger.WorkMove

var ErrCodegraphGuidanceChanged = sessionstore.ErrCodegraphGuidanceChanged

type CodegraphGuidance = sessionstore.CodegraphGuidance

const ExecutionRecordsLimit = sessionstore.ExecutionRecordsLimit

var ErrExecutionsFull = sessionstore.ErrExecutionsFull

var ErrExecutionSourceUnknown = sessionstore.ErrExecutionSourceUnknown

var ErrExecutionTargetRequired = sessionstore.ErrExecutionTargetRequired

var ErrExecutionTargetMissing = sessionstore.ErrExecutionTargetMissing

var ErrExecutionGenerationChanged = sessionstore.ErrExecutionGenerationChanged

type ExecutionSeen = sessionstore.ExecutionSeen

type ArchiveRow = sessionstore.ArchiveRow

type SessionResponsibility = sessionstore.SessionResponsibility

type UnstartedBoardItem = sessionstore.UnstartedBoardItem

type PauseRow = sessionstore.PauseRow

const RestoreRestored = sessionstore.RestoreRestored

const RestoreDismissed = sessionstore.RestoreDismissed

type RestoreRow = sessionstore.RestoreRow

type RestoreBoot = sessionstore.RestoreBoot

type BootReading = sessionstore.BootReading

type Linger = proposalstore.Linger

var ErrNoLinger = proposalstore.ErrNoLinger

type Opened = proposalstore.Opened

var ErrOpenedExists = proposalstore.ErrOpenedExists

var ErrNoOpened = proposalstore.ErrNoOpened

const TableHandoffs = proposalstore.TableHandoffs

const TableRootAssignments = proposalstore.TableRootAssignments

type Reclaim = proposalstore.Reclaim

type ReclaimCount = proposalstore.ReclaimCount

var ErrNoReclaim = proposalstore.ErrNoReclaim

const ProposalOpenLimit = proposalstore.ProposalOpenLimit

const DecisionOpenLimit = proposalstore.DecisionOpenLimit

const DigestKeepLimit = proposalstore.DigestKeepLimit

var ErrNoProposal = proposalstore.ErrNoProposal

var ErrNoDecision = proposalstore.ErrNoDecision

var ErrProposalsFull = proposalstore.ErrProposalsFull

var ErrDecisionsFull = proposalstore.ErrDecisionsFull

type ProposalQuery = proposalstore.ProposalQuery

type ProposalTally = proposalstore.ProposalTally

type UnproposedLine = proposalstore.UnproposedLine

type DecisionQuery = proposalstore.DecisionQuery

type DigestRow = proposalstore.DigestRow

type DigestMove = proposalstore.DigestMove

var ErrWebhookDeliveryConflict = schedulestore.ErrWebhookDeliveryConflict

type ScheduleWebhookDelivery = schedulestore.ScheduleWebhookDelivery

type ScheduleFile = schedulestore.ScheduleFile

var ErrScheduleExists = schedulestore.ErrScheduleExists

type ScheduleRun = schedulestore.ScheduleRun

var ErrBindingConflict = schedulestore.ErrBindingConflict

type WebhookBind = schedulestore.WebhookBind

type SquadLimits = squadstore.SquadLimits

type SquadVersionConflict = squadstore.SquadVersionConflict

var ErrSquadReceiptConflict = squadstore.ErrSquadReceiptConflict

var ErrSquadCapacityFull = squadstore.ErrSquadCapacityFull

var ErrSquadVersionContent = squadstore.ErrSquadVersionContent

type SquadSettingRow = squadstore.SquadSettingRow

type SquadCounts = squadstore.SquadCounts

type SquadEntityRow = squadstore.SquadEntityRow

const MaxSquadEventIDBytes = squadstore.MaxSquadEventIDBytes

const MaxSquadEventPageRows = squadstore.MaxSquadEventPageRows

const MaxSquadEventConversations = squadstore.MaxSquadEventConversations

const MaxSquadEventConversationsBytes = squadstore.MaxSquadEventConversationsBytes

const MaxSquadSnapshotConversations = squadstore.MaxSquadSnapshotConversations

const MaxSquadSnapshotConversationsBytes = squadstore.MaxSquadSnapshotConversationsBytes

var ErrSquadActorUnauthorized = squadstore.ErrSquadActorUnauthorized

var ErrSquadEventInvalid = squadstore.ErrSquadEventInvalid

var ErrSquadEventConflict = squadstore.ErrSquadEventConflict

type SquadSkillEvent = squadstore.SquadSkillEvent

type SquadSkillReceipt = squadstore.SquadSkillReceipt

const MaxSquadSnapshotBytes = squadstore.MaxSquadSnapshotBytes

const MaxSquadRecoveryRows = squadstore.MaxSquadRecoveryRows

var ErrSquadSnapshotTooLarge = squadstore.ErrSquadSnapshotTooLarge

var ErrSquadLaunchUnknown = squadstore.ErrSquadLaunchUnknown

var ErrSquadLaunchConflict = squadstore.ErrSquadLaunchConflict

var ErrSquadConversationTaken = squadstore.ErrSquadConversationTaken

type SquadLaunch = squadstore.SquadLaunch

type SquadActor = squadstore.SquadActor

type SquadSessionBinding = squadstore.SquadSessionBinding

type PendingSquadLaunch = squadstore.PendingSquadLaunch

var ErrSquadSkillFolderExport = squadstore.ErrSquadSkillFolderExport
