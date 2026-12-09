package resourcesvc

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// There is one bounded preparation worker per broker, not one goroutine per
// queue poll. The existing durable lease waiter is its intent and queue bound.
// On restart a poll resumes preparation; an old ready result cannot authorize
// the new service incarnation. No preparation grants or starts compilation.
type resourcePreparationState struct {
	mu       sync.Mutex
	moveMu   sync.Mutex
	running  bool
	request  string
	granting string
	cancel   context.CancelFunc
	done     chan struct{}
	closed   bool
	retry    *resourcePreparationRetry
	// receipts counts the preparation receipts this broker has written. A
	// poll notes it before reading receipts; a different count when it goes
	// to start a preparation means one finished in between, and the next
	// poll reads that receipt instead of measuring again.
	receipts uint64
	// beforeRestart, set only by tests, runs after a poll has read the
	// receipts and decided to start a preparation, before it does.
	beforeRestart func()
}

// The worker hands a temporary failure to the next matching poll in memory.
// Only a prepared ticket or a final refusal belongs in the durable receipt.
type resourcePreparationRetry struct {
	requestID   string
	requestedAt int64
	identity    string
	refusal     model.Refusal
}

type PreparationReceipt struct {
	RequestedAt int64                         `json:"requested_at"`
	Identity    string                        `json:"identity"`
	At          int64                         `json:"at"`
	Ticket      taskresources.AdmissionTicket `json:"ticket"`
	Refusal     *model.Refusal                `json:"refusal,omitempty"`
}

func IsChangedMeasurementRefusal(err error) bool {
	ref, ok := err.(model.Refusal)
	return ok && ref.Status == http.StatusServiceUnavailable && ref.Code == taskresource.MeasurementChangedCode
}

func PreparationIdentity(w ledger.LeaseRow) string {
	return evidenceDigest(struct {
		Session, Callback string
		PID               int
		Start             int64
	}{w.Session, w.CallbackTaskID, w.PID, w.ProcessStart.Unix()})
}

func samePreparationWaiter(current, original ledger.LeaseRow) bool {
	// Lease rows round-trip through SQLite as Unix seconds.
	return current.RequestID == original.RequestID &&
		current.RequestedAt.Unix() == original.RequestedAt.Unix() &&
		PreparationIdentity(current) == PreparationIdentity(original)
}

// LockCompileMove fences a new preparation ticket against lease cancellation
// and competing grant attempts. The caller unlocks after the durable move.
func (s *Service) LockCompileMove() func() {
	s.preparation.moveMu.Lock()
	return s.preparation.moveMu.Unlock
}

func (s *Service) PreparedLease(ctx context.Context, id string, w ledger.LeaseRow) (bool, error) {
	s.preparation.mu.Lock()
	seen := s.preparation.receipts
	s.preparation.mu.Unlock()
	cancelled, err := s.store().Events.LatestEvents(ctx, "resource.preparation.cancelled", []string{id})
	if err != nil {
		return false, model.StoreError(err)
	}
	if _, ok := cancelled[id]; ok {
		return false, model.Refuse(409, "lease_cancelled", "This compile request was cancelled; use a new request to queue again.")
	}
	completed, err := s.store().Events.LatestEvents(ctx, "resource.preparation.completed", []string{id})
	if err != nil {
		return false, model.StoreError(err)
	}
	if _, ok := completed[id]; ok {
		return false, model.Refuse(409, "lease_completed", "This compile lease was released; use a new request to queue again.")
	}
	events, err := s.store().Events.LatestEvents(ctx, "resource.preparation.finished", []string{id})
	if err != nil {
		return false, model.StoreError(err)
	}
	if e, ok := events[id]; ok {
		var r PreparationReceipt
		if json.Unmarshal(e.Payload, &r) != nil {
			return false, model.Refuse(507, "resource_receipt_unknown", "Managed resource service is unavailable.")
		}
		identity := PreparationIdentity(w)
		if r.Identity == identity && r.Refusal != nil && !IsChangedMeasurementRefusal(*r.Refusal) {
			return false, *r.Refusal
		}
		if r.Refusal == nil && r.RequestedAt == w.RequestedAt.Unix() && r.Identity == identity {
			state := &s.preparation
			state.mu.Lock()
			if state.granting != "" {
				state.mu.Unlock()
				return false, nil
			}
			age := s.timing.Now().Unix() - r.At
			ready := age >= 0 && age <= taskresource.PreparationReadySecondsLimit && s.Managed.ConsumeAdmission(r.Ticket)
			if ready {
				state.granting = id
			}
			state.mu.Unlock()
			if ready {
				return true, nil
			}
		}
	}
	s.preparation.mu.Lock()
	hook := s.preparation.beforeRestart
	s.preparation.mu.Unlock()
	if hook != nil {
		hook()
	}
	return false, s.preparation.poll(ctx, s, w, seen)
}

// pollResourcePreparation consumes any temporary failure for w or starts the
// one worker if the poll can still act on the receipt state it observed.
func (state *resourcePreparationState) poll(ctx context.Context, s *Service, w ledger.LeaseRow, seen uint64) error {
	state.mu.Lock()
	if retry := state.retry; retry != nil && retry.requestID == w.RequestID {
		state.retry = nil
		if retry.requestedAt == w.RequestedAt.Unix() && retry.identity == PreparationIdentity(w) {
			state.mu.Unlock()
			return retry.refusal
		}
	}
	if state.closed || state.running || state.granting != "" || state.receipts != seen {
		state.mu.Unlock()
		return nil
	}
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.timing.SweepTimeout)
	run = taskresources.WithCallback(taskresources.WithCaller(run, "heavy.acquire", w.RequestID), w.CallbackTaskID)
	finished := make(chan struct{})
	state.running, state.request, state.cancel, state.done = true, w.RequestID, cancel, finished
	state.mu.Unlock()
	go func() {
		defer close(finished)
		go watchResourcePreparation(run, s.store(), s.timing, cancel, w, finished)
		defer func() {
			cancel()
			state.mu.Lock()
			state.running = false
			state.request = ""
			state.cancel = nil
			state.mu.Unlock()
		}()
		result := PreparationReceipt{RequestedAt: w.RequestedAt.Unix(), Identity: PreparationIdentity(w)}
		if err := s.AdmitHeavy(run); err != nil {
			ref, ok := err.(model.Refusal)
			if !ok {
				ref = model.Refuse(507, "resource_preparation_failed", "Managed resource service is unavailable.")
			}
			result.Refusal = &ref
		} else {
			result.Ticket = s.Managed.AdmissionTicket()
		}
		result.At = s.timing.Now().Unix()
		rec, done := s.timing.Record(run)
		defer done()
		// A cancelled or replaced waiter must not receive a late ready result.
		st, err := s.store().Coord.Lease(rec, s.timing.LeaseKind, s.timing.LeaseKey)
		if err != nil {
			return
		}
		present := false
		for _, current := range st.Waiters {
			if run.Err() == nil && samePreparationWaiter(current, w) && s.timing.Now().Sub(current.AskedAt) <= s.timing.WaiterTTL {
				present = true
				break
			}
		}
		if !present {
			return
		}
		if result.Refusal != nil && IsChangedMeasurementRefusal(*result.Refusal) {
			state.mu.Lock()
			if run.Err() == nil {
				state.retry = &resourcePreparationRetry{w.RequestID, result.RequestedAt, result.Identity, *result.Refusal}
			}
			state.mu.Unlock()
			return
		}
		body, _ := json.Marshal(result)
		if err := s.store().Events.Append(rec, ledger.Event{Kind: "resource.preparation.finished", Subject: w.RequestID, Payload: body}); err != nil {
			log.Printf("resource preparation receipt unavailable: %v", err)
			return
		}
		// Counted before running is cleared: a poll that read the receipts
		// before this one existed sees the count move and does not restart.
		state.mu.Lock()
		state.receipts++
		state.mu.Unlock()
	}()
	return nil
}

// An abandoned poll must not occupy the one preparation worker for the whole
// reclamation deadline. Silence uses the existing lease-waiter liveness rule;
// it is cancellation of preparation, never evidence permitting deletion.
func watchResourcePreparation(ctx context.Context, store Store, timing Timing, cancel context.CancelFunc, w ledger.LeaseRow, done <-chan struct{}) {
	tick := time.NewTicker(timing.LeasePoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-tick.C:
			st, err := store.Coord.Lease(ctx, timing.LeaseKind, timing.LeaseKey)
			present := false
			for _, current := range st.Waiters {
				if samePreparationWaiter(current, w) && timing.Now().Sub(current.AskedAt) <= timing.WaiterTTL {
					present = true
					break
				}
			}
			if err != nil || !present {
				cancel()
				return
			}
		}
	}
}

func (s *Service) CancelPreparation(id string) {
	state := &s.preparation
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.retry != nil && state.retry.requestID == id {
		state.retry = nil
	}
	if state.running && state.request == id && state.cancel != nil {
		state.cancel()
	}
}

func (s *Service) FinishGrant(id string) {
	state := &s.preparation
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.granting == id {
		state.granting = ""
	}
}

// SetPreparationRestartHook installs an observer between receipt inspection
// and the preparation worker's restart decision. Set it before polling.
func SetPreparationRestartHook(s *Service, hook func()) {
	state := &s.preparation
	state.mu.Lock()
	defer state.mu.Unlock()
	state.beforeRestart = hook
}
