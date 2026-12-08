package ledger

import (
	"encoding/json"
	"errors"
	"time"
)

// ErrNoOps is an Ops entry or collection id this store does not hold.
var ErrNoOps = errors.New("no Ops entry or collection has that id")

// ErrOpsFull is a Project already holding as many entries or collections as
// it keeps; nothing was written.
var ErrOpsFull = errors.New("the Project's Ops list is full")

// Why a transcript's row is not a current reading.
const (
	// UsageTranscriptMissing is a transcript read before and gone since: its
	// totals are the last reading's, and there will be no newer one.
	UsageTranscriptMissing = "transcript_missing"
	// UsageTranscriptUnreadable is a transcript that is there and could not be
	// read; its totals, if any, are from before.
	UsageTranscriptUnreadable = "transcript_unreadable"
	// UsageNotYetRead is a transcript, or a session, the ledger has no reading
	// of yet.
	UsageNotYetRead = "not_yet_read"
)

// UsageRow is one transcript's row.
type UsageRow struct {
	Assistant    string
	Conversation string
	Path         string
	// Parent is the session a subagent transcript belongs to; empty for a
	// session's own.
	Parent string
	// TaskID and RootAssignment are what the transcript's first message
	// names: a dispatched child's task, or the Root Assignment that opened it.
	TaskID         string
	RootAssignment string
	// OpeningRead says the first message has been looked at, so it is not
	// read again on every pass.
	OpeningRead bool
	// State is transcript.LedgerState, Spent its per-category totals and
	// Measured its count by part, all as JSON.
	State    json.RawMessage
	Spent    json.RawMessage
	Measured json.RawMessage
	// Size and ModifiedAt are the file as last read; More says that read
	// stopped before its end.
	Size       int64
	ModifiedAt time.Time
	More       bool
	// ReadAt is the last pass that fed this transcript; zero when none has.
	ReadAt time.Time
	// Reason is one of the Usage… constants, or empty.
	Reason string
}

// UsageTaskRef is a child task a session dispatched, and when.
type UsageTaskRef struct {
	ID        string
	CreatedAt time.Time
}

const UsageOverviewTaskLimit = 10000

type UsageDailyRow struct {
	Date, Assistant, Conversation, Parent, TaskID, Project string
	Input, CacheRead, CacheWrite, Output                   float64
}

type UsageOverviewTask struct {
	Project    string
	CreatedAt  time.Time
	SpawnedAt  time.Time `json:"spawned_at"`
	FinishedAt time.Time `json:"finished_at"`
	Result     *struct {
		Status string `json:"status"`
	} `json:"result"`
}
