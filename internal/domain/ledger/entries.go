package ledger

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// BrokerRow is one task as this store holds it.
type BrokerRow struct {
	ID         string
	Project    string
	Repository string
	Assistant  string
	State      string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	SecretHash string
	Record     json.RawMessage
	// Version is the row's compare-and-set counter: what a writer read, and
	// what its write must still find (D08). A new row is 0.
	Version int64
	// Texts is the task's long prose — its instructions, its summary — which
	// lives in its own table (D25, D26) so that nothing on the hot path reads
	// or decodes it. Nil on a row read without it (the beat's, the list's);
	// on a write, each field present is stored and an empty one removed.
	Texts map[string]string
	// GateRespawnFamily is set only while creating a verification-gate
	// descendant. Its separate unique ledger makes the one-descendant rule
	// survive concurrent requests and daemon restarts.
	GateRespawnFamily string
}

// ErrNoTask is "this store has never heard of that id". It is distinct from a
// read failure, which proves nothing about whether the task exists.
var ErrNoTask = errors.New("no such task")

// Event is one persisted fact. Events are never edited: a correction is another
// event. They are deleted only by the retention rule (events_retention.go),
// which keeps every row a reader still needs.
type Event struct {
	Seq     int64           `json:"seq"`
	At      time.Time       `json:"at"`
	Kind    string          `json:"kind"`
	Subject string          `json:"subject"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Effect is one row of the outbox.
type Effect struct {
	ID         int64
	Kind       string
	Subject    string
	Payload    json.RawMessage
	State      string
	Owner      string
	Attempts   int
	CreatedAt  time.Time
	StartedAt  time.Time
	FinishedAt time.Time
	Outcome    string
	// Receipt is the request receipt this effect answers, when a request is
	// waiting on it: finishing the effect completes the receipt in the same
	// transaction (D03).
	Receipt *receipt.Key
}

const EffectPending = "pending"

const EffectStarted = "started"

const EffectDone = "done"

const EffectFailed = "failed"

const EffectUnknown = "unknown"

// RootLanding is a repository landing recorded for a work item.
type RootLanding struct {
	ID           string
	WorkID       string
	SessionID    string
	Repository   string
	Target       string
	Commit       string
	TargetCommit string
	Remote       string
	RemoteCommit string
	RecordedAt   time.Time
}

// ErrRootLandingsFull reports that an item has reached its root landing capacity.
var ErrRootLandingsFull = errors.New("root landings full")

// TodoRow is a to-do as stored: the rules' own value, and the compare-and-set
// counter a write must still find.
type TodoRow struct {
	work.Todo
	Version int64
}

// ErrNoTodo is "no to-do has that id". It is distinct from a read that failed.
var ErrNoTodo = errors.New("no such to-do")

// WorkMove is one row of `moves`.
type WorkMove struct {
	Seq      int64
	WorkID   string
	From     work.Place
	To       work.Place
	State    work.ItemState
	Trigger  string
	Actor    string
	Evidence json.RawMessage
	At       time.Time
}

// ErrNoWork is "no work item has that id", distinct from a read that failed.
var ErrNoWork = errors.New("no such work item")
