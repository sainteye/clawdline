package sessionlifecycle

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type ExecutionRefusal = daemonports.ExecutionRefusal

// ExecutionMachine names the daemon serving execution checks.
func (s *Service) ExecutionMachine() string {
	return s.runtime.MachineID()
}

// ObserveExecutions uses current kernel-pinned or protocol-owned rows. The previous
// generation is withheld from the response whenever a source is unverified.
func (s *Service) ObserveExecutions(ctx context.Context, inv session.Inventory,
	items []session.Session, lives []ownrecords.Live) map[string]string {
	if s.runtime.Store == nil || s.ExecutionMachine() == "" {
		return nil
	}
	seen := make([]store.ExecutionSeen, 0, len(items))
	present := make(map[string]bool, len(items))
	for i, item := range items {
		present[item.ID] = true
		fp := daemonports.ExecutionFingerprintFromIdentity(item, lives[i])
		if fp == "" || !daemonports.CurrentExecution(item, inv) {
			continue
		}
		seen = append(seen, store.ExecutionSeen{ID: item.ID, Source: session.OwningSource(item), Fingerprint: fp})
	}
	// A scan the store already holds commits nothing, so it is not asked
	// (execution_memo.go). The memo is held across the store call.
	key, memoable := executionScanKey(s.ExecutionMachine(), seen, present, inv)
	s.executions.mu.Lock()
	defer s.executions.mu.Unlock()
	if memoable {
		if generations, ok := s.executions.recall(key); ok {
			return generations
		}
	}
	generations, err := sessionstore.New(s.runtime.Store.DB()).ObserveExecutions(ctx, s.ExecutionMachine(), seen, func(id, source string) bool {
		if present[id] {
			return false
		}
		proved, _ := inv.ProvesAbsence(source)
		return proved
	})
	if err != nil {
		s.executions.remember("", false, nil)
		return nil
	}
	s.executions.remember(key, memoable, generations)
	return generations
}

// AdmitExecutionTarget checks a pinned target against a fresh terminal scan.
// It fails closed on missing Cloud identity, unknown process start, partial
// source reads, a replaced process, a missing database or a changed generation.
// Authorization and capability revocation must still be checked by the caller.
func (s *Service) AdmitExecutionTarget(ctx context.Context, machine, id, expected string) error {
	_, err := s.admitExecution(ctx, machine, id, expected, s.runtime.FreshReading)
	return err
}

// admitExecution is AdmitExecutionTarget against the reading read gives. It
// returns that reading, so a write can act on the scan it was admitted by.
func (s *Service) admitExecution(ctx context.Context, machine, id, expected string,
	read func(context.Context) session.Inventory) (inv session.Inventory, err error) {
	if machine == "" || id == "" || expected == "" {
		return inv, &ExecutionRefusal{Code: "execution_target_required"}
	}
	if machine != s.ExecutionMachine() {
		return inv, &ExecutionRefusal{Code: "execution_machine_mismatch"}
	}
	if s.runtime.Store == nil {
		return inv, &ExecutionRefusal{Code: "execution_check_unavailable"}
	}
	readCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	inv = read(readCtx)
	var found *session.Session
	var live ownrecords.Live
	items := make([]session.Session, 0, len(inv.Sessions))
	lives := make([]ownrecords.Live, 0, len(inv.Sessions))
	for _, item := range inv.Sessions {
		if !item.IsAssistant() {
			continue
		}
		items = append(items, item)
		itemLive := s.runtime.LiveOf(item)
		lives = append(lives, itemLive)
		if item.ID != id {
			continue
		}
		if found != nil {
			return inv, &ExecutionRefusal{Code: "execution_source_unknown"}
		}
		copy := item
		found = &copy
		live = itemLive
	}
	if found == nil {
		proved, _ := inv.ProvesAbsence(session.SourceForID(id))
		if proved {
			return inv, &ExecutionRefusal{Code: "execution_target_missing"}
		}
		return inv, &ExecutionRefusal{Code: "execution_source_unknown"}
	}
	if !daemonports.CurrentExecution(*found, inv) || daemonports.ExecutionFingerprintFromIdentity(*found, live) == "" {
		return inv, &ExecutionRefusal{Code: "execution_source_unknown"}
	}
	seen := s.ObserveExecutions(readCtx, inv, items, lives)
	if seen[id] == "" {
		return inv, &ExecutionRefusal{Code: "execution_check_unavailable"}
	}
	if seen[id] != expected {
		return inv, &ExecutionRefusal{Code: "execution_generation_changed"}
	}
	if err := sessionstore.New(s.runtime.Store.DB()).AdmitExecution(readCtx, machine, id, expected); err != nil {
		for _, known := range []error{store.ErrExecutionTargetMissing, store.ErrExecutionGenerationChanged, store.ErrExecutionTargetRequired} {
			if errors.Is(err, known) {
				return inv, &ExecutionRefusal{Code: known.Error()}
			}
		}
		if errors.Is(err, store.ErrExecutionsFull) {
			return inv, &ExecutionRefusal{Code: "execution_records_full"}
		}
		return inv, &ExecutionRefusal{Code: "execution_check_unavailable"}
	}
	return inv, nil
}

// AdmitPinnedSessionRequest is the per-session HTTP admission for callers
// carrying the new target contract. Both headers must be present together.
// Existing clients without either header keep their legacy behavior.
func (s *Service) AdmitPinnedSessionRequest(w http.ResponseWriter, r *http.Request) bool {
	path := strings.TrimPrefix(httptransport.RoutePath(r), "/v1/sessions/")
	segment, _, _ := strings.Cut(path, "/")
	id := httptransport.DecodeSegment(segment)
	return s.AdmitPinnedTarget(w, r, id)
}

// pinAdmission is one pinned target this request has already been admitted
// for. The `/v1/sessions/` entry admits every request under it, and the info
// and skills routes behind it ask again; the second answer is the first one.
type pinAdmission struct{ machine, id, generation string }

type pinAdmissionKey struct{}

// pinnedReading is the reading a pinned request is checked against. A read
// (GET, HEAD) may be answered by a scan that finished within
// app.PinnedReadAgeLimit (capacity.CachePinnedRead), so it does not wait for iTerm2 behind a scan of its
// own. Anything else is about to act on the target and takes a fresh scan,
// as before.
func (s *Service) pinnedReading(r *http.Request) func(context.Context) session.Inventory {
	if s.runtime.RecentReading != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		return func(ctx context.Context) session.Inventory {
			return s.runtime.RecentReading(ctx, time.Duration(httptransport.CapacityLimit(capacity.CachePinnedRead))*time.Second)
		}
	}
	return s.runtime.FreshReading
}

func (s *Service) AdmitPinnedTarget(w http.ResponseWriter, r *http.Request, id string) bool {
	return s.admitPinnedTarget(w, r, id, false)
}

// RecheckPinnedTarget takes a fresh scan after a potentially long operation.
func (s *Service) RecheckPinnedTarget(w http.ResponseWriter, r *http.Request, id string) bool {
	return s.admitPinnedTarget(w, r, id, true)
}

func (s *Service) admitPinnedTarget(w http.ResponseWriter, r *http.Request, id string, recheck bool) bool {
	machine := r.Header.Get("X-Clawdline-Target-Machine")
	generation := r.Header.Get("X-Clawdline-Execution-Generation")
	if machine == "" && generation == "" {
		return true
	}
	admission := pinAdmission{machine: machine, id: id, generation: generation}
	if held, ok := r.Context().Value(pinAdmissionKey{}).(pinAdmission); !recheck && ok && held == admission {
		return true
	}
	read := s.runtime.FreshReading
	if !recheck {
		read = s.pinnedReading(r)
	}
	inv, err := s.admitExecution(r.Context(), machine, id, generation, read)
	if err == nil {
		// The admission and, for a write, the fresh scan it was made against
		// travel with the request: a handler holding this *http.Request
		// sees both, so it neither checks again nor scans again to find the
		// target it was just admitted for (app.WithTakenReading). The request
		// is replaced in place because the route table calls the handlers
		// after this with the same pointer.
		ctx := context.WithValue(r.Context(), pinAdmissionKey{}, admission)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			ctx = app.WithRequestReading(ctx, inv)
		}
		*r = *r.WithContext(ctx)
		return true
	}
	var refusal *ExecutionRefusal
	if !errors.As(err, &refusal) {
		refusal = &ExecutionRefusal{Code: "execution_check_unavailable"}
	}
	status := http.StatusConflict
	switch refusal.Code {
	case "execution_target_required":
		status = http.StatusBadRequest
	case "execution_target_missing":
		status = http.StatusNotFound
	case "execution_source_unknown", "execution_check_unavailable", "execution_records_full":
		status = http.StatusServiceUnavailable
	}
	httptransport.WriteRefusal(w, status, refusal.Code, "The selected Session execution could not be confirmed on this machine.")
	return false
}
