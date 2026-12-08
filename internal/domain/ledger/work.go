package ledger

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/domain/work"
	"github.com/sainteye/clawdline/internal/domain/workflow"
)

// TodoQuery is one page of one owner's to-dos, newest first.
type TodoQuery struct {
	Owner string
	// States narrows the page; empty is every state.
	States []work.TodoState
	// AfterCreated and AfterID are the last row of the page before (a
	// position, not an offset): rows strictly after it in the order.
	AfterCreated int64
	AfterID      string
	Limit        int
}

// ErrWorkFull is a new item refused at WorkOpenLimit.
var ErrWorkFull = errors.New("work items full")

// BacklogQuery is one page of the planned Backlog, in its order: ranked
// first, lowest rank first, then unranked, oldest first.
type BacklogQuery struct {
	Project string
	// After is the last row of the page before, as BacklogCursor wrote it.
	AfterRank    int64
	AfterCreated int64
	AfterID      string
	Limit        int
}

var (
	ErrNoWorkV2                  = errors.New("no such v2 work item")
	ErrWorkV2Full                = errors.New("v2 work items full")
	ErrPlanningV2Full            = errors.New("v2 planning items full")
	ErrDirectTodoFull            = errors.New("direct session todos full")
	ErrDirectTodoImagesFull      = errors.New("direct session todo images full")
	ErrDirectTodoImageBytesFull  = errors.New("direct session todo image bytes full")
	ErrWorkV2DocsFull            = errors.New("v2 work documents full")
	ErrWorkV2ImagesFull          = errors.New("v2 work images full")
	ErrWorkV2ImageBytesFull      = errors.New("v2 work image bytes full")
	ErrWorkV2StepsFull           = errors.New("v2 work steps full")
	ErrWorkV2ProposalsFull       = errors.New("v2 work proposals full")
	ErrHumanInterventionsFull    = errors.New("human interventions full")
	ErrHumanInterventionNotFound = errors.New("human intervention not found")
	// ErrIssueLinkMoved refuses changing the target of a link whose issue
	// already exists: the issue cannot follow it to another tracker.
	ErrIssueLinkMoved = errors.New("issue_sync_already_linked")
)

// IssueLink is one item's link row.
type IssueLink struct {
	WorkID        string
	Target        work.IssueTarget
	Observed      work.IssueObserved
	ExternalKey   string
	URL           string
	LastError     string
	Attempts      int
	NextAttemptAt time.Time
	UpdatedAt     time.Time
}

// The edges a cursor is taken at.
const (
	WorkCursorStart = "start"
	WorkCursorEnd   = "end"
	// Release and Acquire are an item changing owners: the departing
	// session's reading at release, the arriving one's at acquisition.
	WorkCursorRelease = "release"
	WorkCursorAcquire = "acquire"
	// Settled is a later reading of a session whose end (or release) cursor
	// found the ledger behind its transcript, as "settled:end" or
	// "settled:release"; the cursor it settles is never rewritten.
	WorkCursorSettled = "settled"
	// WorkCursorMissing is the state of a unit's own marker row (session "")
	// when the cursor for that edge could not be taken.
	WorkCursorMissing = "cursor_missing"
)

// WorkCursor is one row.
type WorkCursor struct {
	Seq      int64
	UnitKind string
	UnitID   string
	Cycle    string
	Edge     string
	// Session is the conversation the reading is of; empty is the unit's own
	// marker, which says the edge happened, its outcome and whether taking it
	// failed.
	Session string
	At      time.Time
	TakenAt time.Time
	Outcome string
	State   string
	Reading json.RawMessage
}

// WorkCursorUnit names one unit cycle.
type WorkCursorUnit struct {
	Kind, ID, Cycle string
}

// WorkV2Change is one item or step a committed Board write changed: the row as
// it was and as it is.
type WorkV2Change struct {
	Prev, Next         work.ItemV2
	Step               bool
	PrevStep, NextStep work.StepV2
}

// WorkV2Relations reads the bounded relation sets shown on a page of
// Board cards. Each table is read once for the whole page; callers do not
// multiply store round trips by the number of cards.
type WorkV2Relations struct {
	Documents  map[string][]work.DocumentV2
	Images     map[string][]work.ImageV2
	Steps      map[string][]work.StepV2
	StepCounts map[string]WorkV2StepCounts
	Claims     map[string]*work.CreatedViaV2
	Progress   map[string]WorkV2CardProgress
}

// WorkV2StepCounts summarizes an item's to-do steps for Board cards without
// loading every step row into list responses.
type WorkV2StepCounts struct {
	Total     int
	Done      int
	Open      int
	Cancelled int
}

// WorkV2CardProgress is the latest phase transition's card-sized evidence.
// It is read from append-only events rather than the item's edit timestamp.
type WorkV2CardProgress struct {
	PhaseEnteredAt     int64
	DeploymentEvidence string
	NoDeploymentReason string
	// NoLandingReason is why the item's latest entry into deploying rested on
	// no landing (`--no-landing-reason`); empty when it rested on one. It is
	// read from that entry, not the latest event, so it outlives done.
	NoLandingReason string
}

// WorkflowLaunch is a durable intent. A failed intent cannot later bind, and a
// bound intent cannot change its terminal, conversation, or snapshot.
type WorkflowLaunch struct {
	ID             string            `json:"id"`
	SnapshotID     string            `json:"snapshot_id"`
	Snapshot       workflow.Snapshot `json:"snapshot"`
	TerminalID     string            `json:"terminal_id"`
	ConversationID string            `json:"conversation_id"`
	State          string            `json:"state"`
	CreatedAt      int64             `json:"created_at"`
}
