package apiperformance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func closeRuntime(t *testing.T, r *Runtime) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

type memorySnapshotStore struct {
	mu           sync.Mutex
	payload      []byte
	revision     int64
	writeErr     error
	writes       int
	hideStatSize bool
}

func (m *memorySnapshotStore) open(string, map[string]int64) (SnapshotStore, error) {
	return &memorySnapshotHandle{mem: m}, nil
}

type memorySnapshotHandle struct {
	mem *memorySnapshotStore
}

func (h *memorySnapshotHandle) Load() ([]byte, int64, int64, bool, error) {
	h.mem.mu.Lock()
	defer h.mem.mu.Unlock()
	cp := append([]byte(nil), h.mem.payload...)
	if h.mem.hideStatSize {
		return cp, h.mem.revision, 0, false, nil
	}
	return cp, h.mem.revision, int64(len(cp)), true, nil
}

func (h *memorySnapshotHandle) Write(revision int64, payload []byte) (int64, bool, error) {
	h.mem.mu.Lock()
	defer h.mem.mu.Unlock()
	if h.mem.writeErr != nil {
		return 0, false, h.mem.writeErr
	}
	if revision != h.mem.revision {
		return 0, false, ErrUnavailable
	}
	h.mem.payload = append([]byte(nil), payload...)
	h.mem.revision++
	h.mem.writes++
	if h.mem.hideStatSize {
		return 0, false, nil
	}
	return int64(len(h.mem.payload)), true, nil
}

func (h *memorySnapshotHandle) Close() error { return nil }

func TestUnavailableStoreStillServesHonestMemoryAndDoesNotRetry(t *testing.T) {
	openCalls := 0
	r := New(Options{
		Dir: "/synthetic/unwritable",
		OpenStore: func(string, map[string]int64) (SnapshotStore, error) {
			openCalls++
			return nil, ErrUnavailable
		},
	})
	defer closeRuntime(t, r)
	r.Begin("GET /v1/health").Done(200, false)
	var v Reading
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		var err error
		v, err = r.Query(context.Background(), 1, time.Time{})
		if err == nil && v.StorageState == "unavailable" && len(r.events) == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if v.StorageState != "unavailable" || v.StoreFailures != 1 || v.PersistedAtMS != 0 || openCalls != 1 {
		t.Fatalf("disk failure was hidden: %+v openCalls=%d", v, openCalls)
	}
	for range 3 {
		_, _ = r.Query(context.Background(), 1, time.Time{})
	}
	if r.storeFailures.Load() != 1 {
		t.Fatal("reader retried failed disk writes")
	}
}

func TestGracefulStopFlushesQueuedRequestsOnceAndReloads(t *testing.T) {
	mem := &memorySnapshotStore{}
	r := New(Options{Dir: "/synthetic/dir", OpenStore: mem.open})
	for range 20 {
		r.Begin("GET /v1/health").Done(200, false)
	}
	closeRuntime(t, r)

	var h history
	if err := json.Unmarshal(mem.payload, &h); err != nil {
		t.Fatal(err)
	}
	var completed uint64
	for _, b := range h.Minutes {
		completed += b.Total.Completed
	}
	if completed != 20 {
		t.Fatalf("shutdown drain: %d", completed)
	}

	r = New(Options{Dir: "/synthetic/dir", OpenStore: mem.open})
	closeRuntime(t, r)
	h = emptyHistory()
	if err := json.Unmarshal(mem.payload, &h); err != nil {
		t.Fatal(err)
	}
	completed = 0
	for _, b := range h.Minutes {
		completed += b.Total.Completed
	}
	if completed != 20 {
		t.Fatalf("restart replayed completions: %d", completed)
	}
}

func TestCorruptOrFutureSchemaIsUnavailableAndPreserved(t *testing.T) {
	raw := []byte(`{"schema":999}`)
	mem := &memorySnapshotStore{payload: append([]byte(nil), raw...), revision: 1}
	r := New(Options{Dir: "/synthetic/dir", OpenStore: mem.open})
	v, err := r.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	closeRuntime(t, r)
	if v.StorageState != "unavailable" || v.StoreFailures != 1 {
		t.Fatalf("unknown schema was accepted: %+v", v)
	}
	// A rejected schema stays untouched; no empty history is published over it.
	if mem.writes != 0 || !bytes.Equal(mem.payload, raw) {
		t.Fatalf("failed recovery overwrote evidence: writes=%d payload=%q", mem.writes, mem.payload)
	}
}

func TestWriterFailureIsCountedAndPendingSnapshotsCoalesce(t *testing.T) {
	mem := &memorySnapshotStore{writeErr: errors.New("disk full")}
	r := unitRuntime()
	r.openStore = mem.open
	w := r.startStorage("/synthetic/dir")
	loaded := <-w.loaded
	if loaded.err != nil {
		t.Fatal(loaded.err)
	}
	h := emptyHistory()
	h.limits = r.limits
	for i := 0; i < MaxRoutes; i++ {
		h.observe(event{at: time.Now(), route: fmt.Sprintf("GET /%03d", i), status: 200}, MaxRoutes)
	}
	r.persist(w, &h, time.Now())
	close(w.pending)
	<-w.done
	if r.storeFailures.Load() != 1 || *r.storeState.Load() != "unavailable" {
		t.Fatalf("write failure was hidden: count=%d state=%s", r.storeFailures.Load(), *r.storeState.Load())
	}

	r = unitRuntime()
	pending := &storageWorker{pending: make(chan storedSnapshot, 1)}
	h = emptyHistory()
	at := time.Now()
	h.observe(event{at: at, route: "GET /v1/health", status: 200}, MaxRoutes)
	r.persist(pending, &h, at)
	h.observe(event{at: at, route: "GET /v1/health", status: 200}, MaxRoutes)
	r.persist(pending, &h, at.Add(time.Second))
	got := <-pending.pending
	var decoded history
	if err := json.Unmarshal(got.bytes, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Minutes[floor(at.UnixMilli(), 60000)].Total.Completed != 2 {
		t.Fatalf("pending snapshot did not coalesce to latest state: %+v", decoded)
	}
}

func TestUnknownStoreSizeDoesNotOverwriteLastKnownBytes(t *testing.T) {
	mem := &memorySnapshotStore{}
	r := unitRuntime()
	r.openStore = mem.open
	w := r.startStorage("/synthetic/dir")
	if loaded := <-w.loaded; loaded.err != nil {
		t.Fatal(loaded.err)
	}
	h := emptyHistory()
	h.limits = r.limits
	h.observe(event{at: time.Now(), route: "GET /v1/health", status: 200}, MaxRoutes)
	r.persist(w, &h, time.Now())
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		if r.storeBytes.Load() > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	firstSize := r.storeBytes.Load()
	if firstSize <= 0 {
		t.Fatalf("expected positive initial storeBytes, got %d", firstSize)
	}
	mem.mu.Lock()
	mem.hideStatSize = true
	mem.mu.Unlock()
	h.observe(event{at: time.Now(), route: "GET /v1/health", status: 200}, MaxRoutes)
	r.persist(w, &h, time.Now().Add(time.Second))
	close(w.pending)
	<-w.done
	if got := r.storeBytes.Load(); got != firstSize {
		t.Fatalf("unknown stat size overwrote last known storeBytes: got %d, want %d", got, firstSize)
	}
}
