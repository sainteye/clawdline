package ledger

import (
	"errors"
	"time"
)

// ErrTaskExists is a create that found a row already holding that id. It says
// nothing about whether that row is readable, and it changed nothing: a
// dispatch that could not read the row it collided with must not be able to
// write over it (docs/design-decisions.md D05 ②).
var ErrTaskExists = errors.New("a task with that id is already stored")

// ErrGateRespawnExists is a verification-gate family whose one persistent
// descendant has already been admitted.
var ErrGateRespawnExists = errors.New("a verification gate already has a respawn descendant")

// BrokerHead is a task row without its record: the columns lifted beside it,
// and the version that says whether a copy decoded earlier is still this row.
type BrokerHead struct {
	ID         string
	Project    string
	Repository string
	Assistant  string
	State      string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	Version    int64
}

// BrokerTally is the task table in three numbers. Rows are never deleted and
// every write either adds a row or moves one row's version up by one, so two
// equal tallies mean no write happened between them — whatever the writer's
// clock said, which the updated_at a write carries cannot promise.
// TestNoWriteBreaksTheBrokerTally reads every statement that names the table
// and fails on one that does not keep this.
type BrokerTally struct {
	Rows     int64
	Versions int64
	// Through is the newest updated_at, in Unix seconds.
	Through int64
}

// BrokerNote is one note as it is read back.
type BrokerNote struct {
	// Seq is the note's row id: increasing, never reused.
	Seq    int64
	TaskID string
	At     time.Time
	Note   string
}

// BrokerNotice is one completion envelope as this store holds it.
type BrokerNotice struct {
	ID             string
	TaskID         string
	State          string
	Attempts       int
	CreatedAt      time.Time
	LastAttemptAt  time.Time
	NextRetryAt    time.Time
	DeliveredAt    time.Time
	ObservedAt     time.Time
	AcknowledgedAt time.Time
	DeadLetterAt   time.Time
	Recipient      string
	ErrorCode      string
	ErrorMessage   string
	ErrorAt        time.Time
}

// NoticeExpect is what a writer read before it decided: the one transition it
// is allowed to move the notice out of.
type NoticeExpect struct {
	State    string
	Attempts int
}

// ErrNoNotice is "this task has no completion envelope", which is a different
// answer from a read that failed.
var ErrNoNotice = errors.New("no completion notice")

// BrokerWrite is what a change decided: the row to store, and what goes with
// it in the same transaction.
type BrokerWrite struct {
	Row BrokerRow
	// Notice is a completion envelope to open, or nil.
	Notice *BrokerNotice
	Events []Event
	// Effects are the side effects this change owes the world — a tab to
	// close, a message to type. They are recorded here, as intent, and run
	// after the commit (outbox.go).
	Effects []Effect
}

// ErrEffectTaken is an effect this handle does not own, or one that is no
// longer in the state its caller read — somebody else has it, or it is over.
var ErrEffectTaken = errors.New("that effect is not this handle's to run")
