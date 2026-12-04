package apiperformance

import (
	"context"
	"testing"
	"time"
)

func TestSlowRequestLogCapturesBoundsPersistsAndExcludesStreams(t *testing.T) {
	dir := t.TempDir()
	rt := New(Options{Dir: dir, Build: "test-slow"})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = rt.Close(ctx)
	}()

	now := time.Now()
	rt.offer(event{at: now.Add(-3 * time.Second), route: "GET /v1/fast", caller: "local", status: 200, duration: 120 * time.Millisecond})
	rt.offer(event{at: now.Add(-2 * time.Second), route: "GET /v1/stream", caller: "device", status: 200, duration: 3 * time.Second, stream: true})
	rt.offer(event{at: now.Add(-1 * time.Second), route: "GET /v1/slow-a", caller: "local", status: 200, duration: 650 * time.Millisecond})
	rt.offer(event{at: now, route: "POST /v1/slow-b", caller: "cloud", status: 504, duration: 2450 * time.Millisecond, cancelled: true})

	got, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if got.SlowThresholdMS != SlowThresholdMS {
		t.Fatalf("SlowThresholdMS = %d, want %d", got.SlowThresholdMS, SlowThresholdMS)
	}
	if len(got.RecentSlow) != 2 {
		t.Fatalf("expected 2 slow rows, got %d: %+v", len(got.RecentSlow), got.RecentSlow)
	}
	if got.RecentSlow[0].Route != "POST /v1/slow-b" || got.RecentSlow[0].Caller != "cloud" || !got.RecentSlow[0].Cancelled || got.RecentSlow[0].Status != 504 {
		t.Fatalf("newest slow row mismatch: %+v", got.RecentSlow[0])
	}
	if got.RecentSlow[1].Route != "GET /v1/slow-a" || got.RecentSlow[1].Caller != "local" || got.RecentSlow[1].DurationMS < 650 {
		t.Fatalf("older slow row mismatch: %+v", got.RecentSlow[1])
	}
	used, ok := rt.Usage("slow_rows")
	if !ok || used != 2 {
		t.Fatalf("Usage(slow_rows) = %d, %v", used, ok)
	}

	// Verify slow rows survive restart via SQLite persistence.
	closeCtx, cancelClose := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelClose()
	if err := rt.Close(closeCtx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	rt2 := New(Options{Dir: dir, Build: "test-slow"})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = rt2.Close(ctx)
	}()
	reloaded, err := rt2.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("reloaded Query: %v", err)
	}
	if len(reloaded.RecentSlow) != 2 || reloaded.RecentSlow[0].Route != "POST /v1/slow-b" {
		t.Fatalf("persisted slow rows mismatch: %+v", reloaded.RecentSlow)
	}
}

func TestSlowRequestLogEvictsOldestAtBound(t *testing.T) {
	rt := New(Options{
		Dir:   t.TempDir(),
		Build: "test-cap",
		Limit: func(name string) int64 {
			if name == "slow_rows" {
				return 3
			}
			return 0
		},
	})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = rt.Close(ctx)
	}()

	base := time.Now().Add(-10 * time.Second)
	for i := 0; i < 5; i++ {
		rt.offer(event{
			at:       base.Add(time.Duration(i) * time.Second),
			route:    "GET /v1/slow-" + string(rune('a'+i)),
			caller:   "local",
			status:   200,
			duration: 800 * time.Millisecond,
		})
	}
	got, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(got.RecentSlow) != 3 {
		t.Fatalf("expected 3 bounded slow rows, got %d: %+v", len(got.RecentSlow), got.RecentSlow)
	}
	if got.RecentSlow[0].Route != "GET /v1/slow-e" || got.RecentSlow[2].Route != "GET /v1/slow-c" {
		t.Fatalf("eviction order mismatch: %+v", got.RecentSlow)
	}
}

func TestInflightSnapshotTracksFiniteAndExcludesStreams(t *testing.T) {
	rt := New(Options{Dir: t.TempDir(), Build: "test-inflight"})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = rt.Close(ctx)
	}()

	op1 := rt.Begin("GET /v1/orchestrator/inventory")
	op1.SetCaller("local")
	time.Sleep(15 * time.Millisecond)
	op2 := rt.Begin("GET /v1/sessions")
	op2.SetCaller("device")
	selfOp := rt.Begin("GET /v1/api-performance")
	selfOp.SetCaller("local")
	streamOp := rt.Begin("GET /v1/events")
	streamOp.SetCaller("local")
	streamOp.OpenStream()

	got, err := rt.Query(WithObservedOperation(context.Background(), selfOp), 1, time.Now())
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(got.Inflight) != 2 {
		t.Fatalf("expected 2 finite inflight requests (self observer and stream excluded), got %d: %+v", len(got.Inflight), got.Inflight)
	}
	if got.Inflight[0].Route != "GET /v1/orchestrator/inventory" || got.Inflight[0].Caller != "local" {
		t.Fatalf("expected longest-running request first, got %+v", got.Inflight)
	}
	op1.Done(200, false)
	op2.Done(200, false)
	selfOp.Done(200, false)
	streamOp.Done(200, false)

	after, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query after Done: %v", err)
	}
	if len(after.Inflight) != 0 {
		t.Fatalf("expected 0 inflight after Done, got %+v", after.Inflight)
	}
}

func TestPruneSlowNoopDoesNotReallocate(t *testing.T) {
	h := emptyHistory()
	h.limits = HardLimits()
	now := time.Now().UnixMilli()
	for i := 0; i < 50; i++ {
		h.Slow = append(h.Slow, SlowRequest{
			AtMS:       now - int64(i)*1000,
			Route:      "GET /v1/slow",
			Caller:     "local",
			Status:     200,
			DurationMS: 800,
		})
	}
	firstPtr := &h.Slow[0]
	h.pruneSlow(now)
	if len(h.Slow) != 50 || &h.Slow[0] != firstPtr {
		t.Fatalf("expected pruneSlow with no expired rows to keep backing slice in place")
	}
}

func TestSlowRequestDetailSanitizesAndValidates(t *testing.T) {
	got := sanitizeDetail("  repo=2ms ledger=14ms /secret/path;drop   rows=820ms  ")
	if got != "repo=2ms ledger=14ms secretpathdrop rows=820ms" {
		t.Fatalf("sanitizeDetail = %q", got)
	}
	long := sanitizeDetail("a=" + string(make([]byte, MaxSlowDetailBytes+50)))
	if len(long) > MaxSlowDetailBytes {
		t.Fatalf("sanitizeDetail exceeded bound: len=%d", len(long))
	}
	h := emptyHistory()
	h.Slow = []SlowRequest{{AtMS: time.Now().UnixMilli(), Route: "GET /v1/x", Status: 200, DurationMS: 600, Detail: "bad/char;here"}}
	if err := validateHistory(h); err == nil {
		t.Fatalf("expected validateHistory to reject invalid Detail characters")
	}
	h.Slow[0].Detail = "repo=1ms rows=599ms"
	if err := validateHistory(h); err != nil {
		t.Fatalf("expected valid Detail to pass validateHistory: %v", err)
	}
}
