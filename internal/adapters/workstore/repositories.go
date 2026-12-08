// Package workstore persists work and board state in the shared SQLite database.
package workstore

import (
	"context"
	"database/sql"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
)

type scanner = ledger.Scanner
type BrokerRow = ledger.BrokerRow
type TodoRow = ledger.TodoRow
type WorkMove = ledger.WorkMove
type Event = ledger.Event
type Effect = ledger.Effect
type ReceiptKey = ledger.ReceiptKey
type ReceiptAnswer = ledger.ReceiptAnswer
type Opened = proposalstore.Opened
type DigestRow = proposalstore.DigestRow

var ErrConflict = sqlitedb.ErrConflict
var ErrNoDecision = proposalstore.ErrNoDecision
var ErrProposalsFull = proposalstore.ErrProposalsFull
var ErrDecisionsFull = proposalstore.ErrDecisionsFull
var ErrNoOps = usagestore.ErrNoOps
var ErrOpsFull = usagestore.ErrOpsFull

func reading() error           { return sqlitedb.Reading() }
func classify(err error) error { return sqlitedb.Classify(err) }

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// Policy carries the work capacities registered by the store bootstrap.
type Policy struct {
	CursorRows, OpenItems, PlanningItems, Assignments, Documents, Images int64
	ImageItemBytes, ImageStoreBytes, Steps, DirectTodos, Proposals       int64
	OpenInterventions, Interventions, RecentInterventions                int
	WorkflowSnapshotBytes                                                int
}

type repository struct {
	base      *sqlitedb.DB
	policy    Policy
	images    *MediaFiles
	landingTx func(context.Context, *sql.Tx, *int64) LandingTx
	observer  atomic.Pointer[func([]WorkV2Change)]
}

// Repositories lends domain-specific access to one database. The caller owns
// the database and its lifetime.
type Repositories struct {
	Board       BoardStore
	Workflow    WorkflowStore
	Items       ItemStore
	Assignments AssignmentStore
	Gates       GateStore
	Todos       TodoStore
	Media       MediaStore
}

func New(db *sqlitedb.DB, images *MediaFiles, policy Policy, landingTx func(context.Context, *sql.Tx, *int64) LandingTx) Repositories {
	r := &repository{base: db, policy: policy, images: images, landingTx: landingTx}
	return Repositories{
		Board:       BoardStore{r},
		Workflow:    WorkflowStore{r},
		Items:       ItemStore{r},
		Assignments: AssignmentStore{r},
		Gates:       GateStore{r},
		Todos:       TodoStore{r},
		Media:       MediaStore{r},
	}
}

type BoardStore struct{ *repository }

type WorkflowStore struct{ *repository }

type ItemStore struct{ *repository }

type AssignmentStore struct{ *repository }

type GateStore struct{ *repository }

type TodoStore struct{ *repository }

type MediaStore struct{ *repository }

func NewMediaFiles(dir string, batchBytes int64, orphanAge time.Duration) *MediaFiles {
	return &MediaFiles{dir: ReferenceImagesDir(dir), batchBytes: batchBytes, orphanAge: orphanAge}
}

func EnsureSchema(db *sql.DB) error {
	if err := openWork(db); err != nil {
		return err
	}
	if err := openWorkV2(db); err != nil {
		return err
	}
	return sqlitedb.ApplyDDL(db, voiceWorkSchema, workflowSchema)
}

// These schemas run at separate points in the store's migration order.
func EnsureTodoSchema(db *sql.DB) error         { return openTodos(db) }
func EnsureInterventionSchema(db *sql.DB) error { return openHumanInterventions(db) }
func EnsureCursorSchema(db *sql.DB) error       { return openWorkCursors(db) }
