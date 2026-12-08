package brokerstate

import (
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/receipt"
)

// The two resources.
const (
	ResourceCompile = "heavy_compile"
	ResourceLanding = "landing"
	ResourceRestart = "daemon_restart"
	// compileKey is the compile slot's one key: the machine has one slot.
	CompileKey = "machine"
)

const (
	// leaseRenewal is how long a renewal proves a holder alive (the Swift
	// lease's renewalDeadline): a holder that renews every 20 seconds misses
	// two before its proof lapses.
	LeaseRenewal = 60 * time.Second
	// waiterSilence is how long a waiter may go without asking and still hold
	// its place at the head (waiterDeadline): 24 polls at five seconds.
	WaiterSilence = 120 * time.Second
	// waiterForgotten is when a silent waiter's row is removed: it asked once,
	// half an hour ago, and has not asked since.
	WaiterForgotten = 30 * time.Minute
	// LeaseQueueLimit is how many waiters one lease keeps (the Swift lease's
	// queueDepthLimit). Past it a new asker is refused with 429 queue_full —
	// registered as `leases.queue` in the capacity register.
	LeaseQueueLimit = 32
	// leaseRetry is how long a queued asker is told to wait before asking
	// again.
	LeaseRetry       = 5
	LeaseHolderLabel = 200
	LeaseReasonLabel = 500
)

// LeaseRequest is one ask for a lease.
type LeaseRequest struct {
	Resource string
	// Checkout names the working tree a landing lease is for. A compile slot
	// has no key of its own.
	Checkout string
	// RequestID is the asker's own lowercase UUID and the one proof of
	// ownership: whoever holds it renews and releases, nobody else does.
	RequestID string
	Holder    string
	Reason    string
	// Session is the conversation id whose presence proves the asker alive
	// (#36: a session is named by its conversation, never by its terminal).
	Session        string
	CallbackTaskID string
	// PID is the process whose existence proves it alive; ProcessStart, when
	// given, tells that process from a later one with the same pid.
	PID          int
	ProcessStart time.Time
	Phase        string
}

// LeaseView is one lease as a reader sees it.
type LeaseView struct {
	Resource string
	Key      string
	Holder   *LeaseHolder
	Queue    []LeaseWaiter
}

// LeaseHolder is the holder, with the proof it is judged by.
type LeaseHolder struct {
	LeaseID        string
	RequestID      string
	Holder         string
	Reason         string
	Session        string
	CallbackTaskID string
	PID            int
	AcquiredAt     time.Time
	RenewedAt      time.Time
	Phase          string
	HeldSeconds    int
	RenewalAge     int
	Liveness       string
	LivenessWhy    string
}

// LeaseWaiter is one asker in line.
type LeaseWaiter struct {
	RequestID      string
	Holder         string
	Reason         string
	Session        string
	CallbackTaskID string
	PID            int
	Position       int
	RequestedAt    time.Time
	Waited         int
	Proving        bool
}

// LeaseStoreError is a store failure said as a refusal.
func LeaseStoreError(err error) error {
	var ref model.Refusal
	if errors.As(err, &ref) {
		return ref
	}
	if errors.Is(err, receipt.ErrBusy) {
		return model.RefuseWith(http.StatusServiceUnavailable, "orchestrator_store_busy",
			"Another writer held the broker's store longer than this one waits; nothing was changed. Retry.",
			map[string]any{"retry_after": 1})
	}
	return model.RefuseWith(http.StatusServiceUnavailable, "orchestrator_store_unavailable",
		"The broker's store could not be read; nothing was changed.", map[string]any{"cause": err.Error()})
}
