package store

import (
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	"github.com/sainteye/clawdline/internal/adapters/workstore"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// Work data aliases keep consumer signatures independent of the SQLite adapter.
type BacklogQuery = workstore.BacklogQuery
type BoardSettings = workstore.BoardSettings
type DirectTodoImagePayload = workstore.DirectTodoImagePayload
type DueIssueLink = workstore.DueIssueLink
type EpicRootParent = workstore.EpicRootParent
type IssueLink = workstore.IssueLink
type PendingAcceptance = workstore.PendingAcceptance
type ReferenceImageFileStats = workstore.ReferenceImageFileStats
type RootLanding = ledger.RootLanding
type TodoQuery = workstore.TodoQuery
type WorkCursor = workstore.WorkCursor
type WorkCursorUnit = workstore.WorkCursorUnit
type WorkGateAuthorization = workstore.WorkGateAuthorization
type WorkGateDue = workstore.WorkGateDue
type WorkGateEscalationRecord = workstore.WorkGateEscalationRecord
type WorkGateExport = workstore.WorkGateExport
type WorkGateFeedback = workstore.WorkGateFeedback
type WorkGateMetrics = workstore.WorkGateMetrics
type WorkTx = workstore.WorkTx
type WorkV2CardProgress = workstore.WorkV2CardProgress
type WorkV2Change = workstore.WorkV2Change
type WorkV2ProjectCount = workstore.WorkV2ProjectCount
type WorkV2Relations = workstore.WorkV2Relations
type WorkV2StepCounts = workstore.WorkV2StepCounts
type WorkV2Tx = workstore.WorkV2Tx
type WorkflowCounts = workstore.WorkflowCounts
type WorkflowLaunch = workstore.WorkflowLaunch

var ErrDirectTodoFull = workstore.ErrDirectTodoFull
var ErrDirectTodoImageBytesFull = workstore.ErrDirectTodoImageBytesFull
var ErrDirectTodoImagesFull = workstore.ErrDirectTodoImagesFull
var ErrHumanInterventionNotFound = workstore.ErrHumanInterventionNotFound
var ErrHumanInterventionsFull = workstore.ErrHumanInterventionsFull
var ErrIssueLinkMoved = workstore.ErrIssueLinkMoved
var ErrNoBoardSettings = workstore.ErrNoBoardSettings
var ErrNoWorkGateRound = workstore.ErrNoWorkGateRound
var ErrNoWorkV2 = workstore.ErrNoWorkV2
var ErrPlanningV2Full = workstore.ErrPlanningV2Full
var ErrReferenceImageMismatch = workstore.ErrReferenceImageMismatch
var ErrReferenceImageMissing = workstore.ErrReferenceImageMissing
var ErrWorkFull = workstore.ErrWorkFull
var ErrWorkGateActive = workstore.ErrWorkGateActive
var ErrWorkGateEscalated = workstore.ErrWorkGateEscalated
var ErrWorkGateRoundsFull = workstore.ErrWorkGateRoundsFull
var ErrWorkV2DocsFull = workstore.ErrWorkV2DocsFull
var ErrWorkV2Full = workstore.ErrWorkV2Full
var ErrWorkV2ImageBytesFull = workstore.ErrWorkV2ImageBytesFull
var ErrWorkV2ImagesFull = workstore.ErrWorkV2ImagesFull
var ErrWorkV2ProposalsFull = workstore.ErrWorkV2ProposalsFull
var ErrWorkV2StepsFull = workstore.ErrWorkV2StepsFull
var ErrWorkflowConversationTaken = workstore.ErrWorkflowConversationTaken
var ErrWorkflowLaunchConflict = workstore.ErrWorkflowLaunchConflict
var ErrWorkflowLaunchUnknown = workstore.ErrWorkflowLaunchUnknown
var ErrWorkflowSnapshotTooLarge = workstore.ErrWorkflowSnapshotTooLarge

const WorkCursorStart = workstore.WorkCursorStart
const WorkCursorEnd = workstore.WorkCursorEnd
const WorkCursorAcquire = workstore.WorkCursorAcquire
const WorkCursorRelease = workstore.WorkCursorRelease
const WorkCursorSettled = workstore.WorkCursorSettled
const WorkCursorMissing = workstore.WorkCursorMissing

// WorkOpenLimit is the most open work items — on the board and not closed,
// or planned in the Backlog — this store keeps. It is the register's
// `work.open` row: at it a new item is refused (ErrWorkFull), nothing is let
// go, because every one of them is a person's plan (board-redesign §5.3).
const WorkOpenLimit = 2_000

// WorkCursorRowLimit is how many cursor rows the table keeps (capacity row
// usage.work_cursor_rows). Past it the oldest rows go: they are a journal of
// measurements, and the ledger itself still holds every session's cumulative
// totals, so what is lost is only how an old unit's cost was split.
const WorkCursorRowLimit = 50_000

const (
	WorkV2OpenLimit       = 2_000
	WorkV2PlanningLimit   = 1_000
	WorkV2AssignmentLimit = 4_000
	WorkV2DocumentLimit   = 32
	WorkV2ImageLimit      = 6
	WorkV2ImageItemLimit  = 15 << 20
	WorkV2ImageTotalLimit = 512 << 20
	WorkV2StepLimit       = 128
	DirectTodoV2Limit     = 500
	WorkV2ProposalLimit   = 500
)

const (
	HumanInterventionsOpenLimit   = 8
	HumanInterventionsTotalLimit  = 2000
	HumanInterventionsRecentLimit = 5
)

const MaxWorkflowSnapshotBytes = 1 << 20

const (
	// ReferenceImageBatchLimit is how many bytes of pictures one step of the
	// move out of the database carries: read, written, verified and cleared
	// in one transaction. A picture larger than it still moves, alone.
	ReferenceImageBatchLimit = 32 << 20
	// ReferenceImageOrphanAgeLimit is how old a file no row names has to be
	// before the sweep removes it.
	ReferenceImageOrphanAgeLimit = time.Hour
	// ReferenceImageSweepIntervalLimit is how often the daemon sweeps, after
	// the sweep every Open runs; the events prune runs on the same clock
	// (MaintainEvery).
	ReferenceImageSweepIntervalLimit = 6 * time.Hour
)

// MoveOf is the row a change writes.
func MoveOf(id string, c work.Change, at time.Time) WorkMove {
	evidence := c.Evidence
	if evidence == nil {
		evidence = map[string]any{}
	}
	body, _ := json.Marshal(evidence)
	return WorkMove{WorkID: id, From: c.From, To: c.To, State: c.State, Trigger: c.Trigger, Actor: c.Actor,
		Evidence: body, At: at}
}

func workPolicy() workstore.Policy {
	return workstore.Policy{
		CursorRows:            WorkCursorRowLimit,
		OpenItems:             WorkV2OpenLimit,
		PlanningItems:         WorkV2PlanningLimit,
		Assignments:           WorkV2AssignmentLimit,
		Documents:             WorkV2DocumentLimit,
		Images:                WorkV2ImageLimit,
		ImageItemBytes:        WorkV2ImageItemLimit,
		ImageStoreBytes:       WorkV2ImageTotalLimit,
		Steps:                 WorkV2StepLimit,
		DirectTodos:           DirectTodoV2Limit,
		Proposals:             WorkV2ProposalLimit,
		OpenInterventions:     HumanInterventionsOpenLimit,
		Interventions:         HumanInterventionsTotalLimit,
		RecentInterventions:   HumanInterventionsRecentLimit,
		WorkflowSnapshotBytes: MaxWorkflowSnapshotBytes,
	}
}
