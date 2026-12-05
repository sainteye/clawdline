package apiperformance

import (
	"encoding/json"
	"errors"
	"math"
	"time"
)

// SnapshotStore persists bounded serialized history snapshots with revision
// compare-and-swap fencing so a losing daemon boot cannot overwrite a newer boot.
type SnapshotStore interface {
	Load() (payload []byte, revision int64, storeBytes int64, err error)
	Write(revision int64, payload []byte, maxSnapshotBytes int64) (storeBytes int64, err error)
	Close() error
}

// StoreOpener opens an owner-local SnapshotStore under dir using the resolved
// capacity limits ("store", "snapshot", "query_seconds", ...).
type StoreOpener func(dir string, limits map[string]int64) (SnapshotStore, error)

type loadResult struct {
	history history
	err     error
}
type storedSnapshot struct {
	bytes []byte
	at    int64
}
type storageWorker struct {
	loaded  chan loadResult
	pending chan storedSnapshot
	done    chan struct{}
}

func cloneLimits(limits map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(limits))
	for k, v := range limits {
		out[k] = v
	}
	return out
}

func loadAndValidate(store SnapshotStore) (history, int64, int64, error) {
	h := emptyHistory()
	payload, revision, storeBytes, err := store.Load()
	if err != nil {
		return h, 0, 0, err
	}
	if len(payload) > 0 {
		if err = json.Unmarshal(payload, &h); err != nil {
			return emptyHistory(), 0, 0, ErrUnavailable
		}
		if err = validateHistory(h); err != nil {
			return emptyHistory(), 0, 0, err
		}
		h.prune(time.Now().UnixMilli())
	}
	return h, revision, storeBytes, nil
}

func validateHistory(h history) error {
	if h.Schema != 1 || len(h.Minutes) > MaxMinutes || len(h.Hours) > MaxHours || len(h.Routes) > MaxRoutes || len(h.LossHours) > MaxHours || h.Minutes == nil || h.Hours == nil || h.Routes == nil {
		return ErrUnavailable
	}
	for i, m := range []map[int64]*bucket{h.Minutes, h.Hours} {
		width := int64(60000)
		if i == 1 {
			width = 3600000
		}
		for key, b := range m {
			if b == nil || b.Start != key || key < 0 || key%width != 0 || len(b.Routes) > MaxRoutes+1 || b.Routes == nil || len(b.Source.Build) > MaxRouteBytes || len(b.Source.BootID) > 32 {
				return ErrUnavailable
			}
			for word, v := range b.Coverage {
				if v>>60 != 0 || (i == 0 && word > 0 && v != 0) {
					return ErrUnavailable
				}
			}
			for route := range b.Routes {
				if len(route) > MaxRouteBytes {
					return ErrUnavailable
				}
			}
		}
	}
	for route := range h.Routes {
		if len(route) > MaxRouteBytes {
			return ErrUnavailable
		}
	}
	for _, hour := range h.LossHours {
		if hour <= 0 || hour%3600000 != 0 {
			return ErrUnavailable
		}
	}
	if len(h.Slow) > MaxSlowRows {
		return ErrUnavailable
	}
	for _, row := range h.Slow {
		if row.AtMS <= 0 || len(row.Route) > MaxRouteBytes || row.DurationMS < 0 || math.IsNaN(row.DurationMS) || math.IsInf(row.DurationMS, 0) {
			return ErrUnavailable
		}
		if row.Caller != "" && sanitizeCaller(row.Caller) != row.Caller {
			return ErrUnavailable
		}
		if row.Detail != "" && !isValidDetail(row.Detail) {
			return ErrUnavailable
		}
	}
	return nil
}

func (r *Runtime) startStorage(dir string) *storageWorker {
	w := &storageWorker{loaded: make(chan loadResult, 1), pending: make(chan storedSnapshot, 1), done: make(chan struct{})}
	go func() {
		defer close(w.done)
		h := emptyHistory()
		var (
			store      SnapshotStore
			revision   int64
			storeBytes int64
			err        error
		)
		if r.openStore == nil || dir == "" {
			err = ErrUnavailable
			r.setStoreState("unavailable")
		} else {
			store, err = r.openStore(dir, cloneLimits(r.limits))
			if err == nil {
				h, revision, storeBytes, err = loadAndValidate(store)
			}
			if err != nil {
				if store != nil {
					_ = store.Close()
					store = nil
				}
				r.storeFailures.Add(1)
				r.setStoreState("unavailable")
			} else {
				r.setStoreState("ok")
				r.storeAt.Store(h.PersistedAt)
				r.storeBytes.Store(storeBytes)
			}
		}
		w.loaded <- loadResult{h, err}
		if store != nil {
			defer store.Close()
		}
		disabled := err != nil
		for snapshot := range w.pending {
			if disabled {
				continue
			}
			size, writeErr := store.Write(revision, snapshot.bytes, r.Limit("snapshot"))
			if writeErr != nil {
				r.storeFailures.Add(1)
				r.setStoreState("unavailable")
				// Zero automatic retries. Restart is the explicit recovery boundary.
				disabled = true
				continue
			}
			revision++
			r.storeAt.Store(snapshot.at)
			r.storeBytes.Store(size)
		}
	}()
	return w
}

func (r *Runtime) persist(w *storageWorker, h *history, now time.Time) {
	if *r.storeState.Load() != "ok" {
		return
	}
	h.prune(now.UnixMilli())
	h.PersistedAt = now.UnixMilli()
	h.Dropped = r.dropped.Load()
	h.LossHours = r.lossHoursAt(now.UnixMilli())
	h.UnlocatedLoss = r.unlocatedLoss.Load()
	payload, err := json.Marshal(h)
	r.snapshotUsed.Store(int64(len(payload)))
	if err != nil || int64(len(payload)) > r.Limit("snapshot") {
		r.storeFailures.Add(1)
		r.setStoreState("snapshot_too_large")
		return
	}
	s := storedSnapshot{payload, h.PersistedAt}
	select {
	case w.pending <- s:
	default:
		// One pending snapshot, coalesced to the latest cumulative state.
		select {
		case <-w.pending:
		default:
		}
		select {
		case w.pending <- s:
		default:
		}
	}
}

// IsUnavailable is intentionally independent of storage error strings, which
// may include filesystem paths and must never be sent to a reader.
func IsUnavailable(err error) bool { return errors.Is(err, ErrUnavailable) }
