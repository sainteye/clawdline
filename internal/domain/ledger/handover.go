package ledger

import (
	"encoding/json"
	"errors"
	"time"
)

// Linger is one finished child's tab, owed a close at Deadline (#26).
//
// It is stored because the Swift app kept it in memory, and "Seventeen of the
// eighteen tabs left standing had a restart inside their three minutes"
// (`3a7adb8e`). The row is written by the settlement that owes it, in the same
// transaction, and removed by the transaction that records the close as an
// effect — so a restart between the two finds either the row or the effect,
// never neither.
type Linger struct {
	Task      string
	Backend   string
	Pane      string
	Session   string
	Deadline  time.Time
	CreatedAt time.Time
}

// ErrNoLinger is a linger that is no longer owed — another pass or broker
// already took it.
var ErrNoLinger = errors.New("no such linger")

// Opened is a handoff or a Feature Root as the store keeps it: an id, the
// state column a list is filtered by, and the record the broker owns the shape
// of. The two routes keep the same four columns in two tables, because they
// are two things with two lifecycles and a reader must never find one in a
// list of the other (the dispatch role contract's "Root Assignment … carries
// no child, handoff … lineage").
type Opened struct {
	ID        string
	State     string
	Record    json.RawMessage
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ErrOpenedExists is a create that found the id taken.
var ErrOpenedExists = errors.New("already stored")

// ErrNoOpened is a read of an id this store has never held.
var ErrNoOpened = errors.New("not stored")

const TableHandoffs = "broker_handoffs"

const TableRootAssignments = "broker_root_assignments"

// Reclaim is what the sweep last decided about one task's checkout or task
// directory, and since when it has decided that.
//
// It exists for #46: the Swift app re-discovered the same checkouts it could
// not remove every six hours and wrote `worktree.kept` again each time — 3,699
// events from 158 tasks, one of them 188 times. Here a decision is said once:
// the event is written only when a subject's outcome or reason changes, and
// the row carries how long it has stood.
type Reclaim struct {
	Task    string
	Subject string
	Outcome string
	Reason  string
	Bytes   int64
	Detail  json.RawMessage
	FirstAt time.Time
	LastAt  time.Time
}
