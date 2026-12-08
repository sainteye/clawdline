package ledger

import (
	"errors"
	"time"
)

// ErrCoordinatorExists is an insert that found a role already stored.
var ErrCoordinatorExists = errors.New("a coordinator is already stored")

// CoordinatorExpect is the compare-and-set a role write is made against: the
// role id and the generation the writer read. Nil means "there is no role".
type CoordinatorExpect struct {
	ID         string
	Generation int64
}

// CoordinatorStatus is what the stored role is, as the Swift app's inspection
// names it: absent, ready, or one of the two ways a row can be there and not
// be a record this daemon can act on.
type CoordinatorStatus string

const CoordinatorAbsent CoordinatorStatus = "absent"

const CoordinatorReady CoordinatorStatus = "ready"

const CoordinatorCorrupt CoordinatorStatus = "corrupt"

const CoordinatorUnsupported CoordinatorStatus = "unsupported"

// LeaseRow is one holder or one waiter of a lease.
type LeaseRow struct {
	Resource  string
	Key       string
	RequestID string
	// LeaseID is set on a holder only.
	LeaseID string
	Holder  string
	Reason  string
	// Session is the conversation id whose presence proves the holder or
	// waiter alive; PID and ProcessStart are the process that does. Either,
	// both or neither may be given.
	Session        string
	CallbackTaskID string
	PID            int
	ProcessStart   time.Time
	RequestedAt    time.Time
	AcquiredAt     time.Time
	RenewedAt      time.Time
	// AskedAt is a waiter's last ask.
	AskedAt time.Time
	Phase   string
}

// LeaseState is one lease as a decision reads it: its holder, if any, and
// its waiters, oldest first.
type LeaseState struct {
	Resource string
	Key      string
	Holder   *LeaseRow
	Waiters  []LeaseRow
	// Blockers are holders of other resources that must not overlap this one.
	Blockers []LeaseRow
}

// LeaseChange is what a decision writes. The rows it names replace or remove
// the ones stored; nothing else about the lease is touched.
type LeaseChange struct {
	// SetHolder replaces the holder; ClearHolder removes it.
	SetHolder   *LeaseRow
	ClearHolder bool
	// PutWaiters are inserted or replaced by request id; DropWaiters removed.
	PutWaiters  []LeaseRow
	DropWaiters []string
	Events      []Event
}

func (c LeaseChange) Empty() bool {
	return c.SetHolder == nil && !c.ClearHolder && len(c.PutWaiters) == 0 && len(c.DropWaiters) == 0 &&
		len(c.Events) == 0
}

// WaitRow is one file wait: a repository's paths held by an owner session,
// and the sessions waiting for it to let them go.
type WaitRow struct {
	ID               string
	Repository       string
	Paths            []string
	Owner            string
	ReleaseCondition string
	CreatedAt        time.Time
	ReleasedAt       time.Time
	ReleaseCommit    string
	ReleaseNote      string
	Waiters          []WaiterRow
}

// WaiterRow is one session waiting on a wait.
type WaiterRow struct {
	Waiter             string
	Reason             string
	CreatedAt          time.Time
	RequestDeliveredAt time.Time
	ReleaseDeliveredAt time.Time
	CancelledAt        time.Time
}

// Open reports whether the waiter still waits: not cancelled, and not told
// of a release.
func (w WaiterRow) Open() bool { return w.CancelledAt.IsZero() && w.ReleaseDeliveredAt.IsZero() }

// WaitChange is what a wait decision writes.
type WaitChange struct {
	// Put inserts or replaces the wait row itself (not its waiters).
	Put *WaitRow
	// PutWaiters inserts or replaces waiters of the wait named by WaitID.
	WaitID     string
	PutWaiters []WaiterRow
	Events     []Event
	Effects    []Effect
}
