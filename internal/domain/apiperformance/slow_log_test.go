package apiperformance

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSlowRequestLogCapturesBoundsPersistsAndExcludesStreams(t *testing.T) {
	mem := &memorySnapshotStore{}
	dir := "/synthetic/slow-log"
	rt := New(Options{Dir: dir, Build: "test-slow", OpenStore: mem.open})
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

	// Verify slow rows survive restart via snapshot persistence.
	closeCtx, cancelClose := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelClose()
	if err := rt.Close(closeCtx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	rt2 := New(Options{Dir: dir, Build: "test-slow", OpenStore: mem.open})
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
	got := sanitizeDetail("  repo=2ms ledger=14ms /secret/path;drop   rows=820ms  ", MaxSlowDetailBytes)
	if got != "repo=2ms ledger=14ms secretpathdrop rows=820ms" {
		t.Fatalf("sanitizeDetail = %q", got)
	}
	long := sanitizeDetail("a="+strings.Repeat("x", MaxSlowDetailBytes+25), MaxSlowDetailBytes)
	if len(long) != MaxSlowDetailBytes {
		t.Fatalf("sanitizeDetail allowed-byte truncation len=%d, want %d", len(long), MaxSlowDetailBytes)
	}
	lowered := sanitizeDetail("repo=2ms ledger=14ms rows=820ms", 16)
	if len(lowered) != 16 {
		t.Fatalf("sanitizeDetail lowered bound len=%d, want 16 (%q)", len(lowered), lowered)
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

func TestSlowRequestRetainsRouteNameWhenRouteTableOverflows(t *testing.T) {
	rt := New(Options{
		Dir:    t.TempDir(),
		Build:  "test-overflow-slow",
		Routes: 2,
		Limit: func(name string) int64 {
			if name == "slow_detail_bytes" {
				return 20
			}
			return 0
		},
	})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = rt.Close(ctx)
	}()

	now := time.Now()
	rt.offer(event{at: now, route: "GET /v1/r1", status: 200, duration: 10 * time.Millisecond})
	rt.offer(event{at: now, route: "GET /v1/r2", status: 200, duration: 10 * time.Millisecond})
	rt.offer(event{at: now, route: "GET /v1/r3-overflow", detail: "repo=2ms ledger=14ms rows=900ms", status: 200, duration: 920 * time.Millisecond})

	got, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(got.RecentSlow) != 1 {
		t.Fatalf("expected 1 slow row, got %+v", got.RecentSlow)
	}
	if got.RecentSlow[0].Route != "GET /v1/r3-overflow" {
		t.Fatalf("expected real route name on overflow slow row, got %q", got.RecentSlow[0].Route)
	}
	if len(got.RecentSlow[0].Detail) != 20 {
		t.Fatalf("expected runtime slow_detail_bytes=20 cap, got len=%d (%q)", len(got.RecentSlow[0].Detail), got.RecentSlow[0].Detail)
	}
}

func TestBeginLongPollWaitExcludesIdleWaitButKeepsRealWork(t *testing.T) {
	rt := New(Options{Dir: t.TempDir(), Build: "test-longpoll"})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = rt.Close(ctx)
	}()

	// Case 1: Idle wait (including nested BeginWait) followed by short post-wake work.
	startBefore := time.Now().UnixMilli()
	op := rt.Begin("POST /v1/browser/host/poll")
	ctx := WithObservedOperation(context.Background(), op)
	endOuter := BeginLongPollWait(ctx)
	endInner := BeginLongPollWait(ctx)

	during, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query during wait: %v", err)
	}
	if len(during.Inflight) != 0 {
		t.Fatalf("expected waiting long-poll to be excluded from Inflight, got %+v", during.Inflight)
	}
	time.Sleep(260 * time.Millisecond)
	endInner()
	stillWaiting, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query during outer wait: %v", err)
	}
	if len(stillWaiting.Inflight) != 0 {
		t.Fatalf("expected outer wait to remain excluded after inner end, got %+v", stillWaiting.Inflight)
	}
	time.Sleep(280 * time.Millisecond)
	endOuter()

	// Immediately after wake, Inflight must show the resumed call with its
	// original StartedAtMS and an ElapsedMS that excludes the 540ms idle wait.
	resumed, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query after wake: %v", err)
	}
	if len(resumed.Inflight) != 1 {
		t.Fatalf("expected 1 resumed inflight request, got %+v", resumed.Inflight)
	}
	if resumed.Inflight[0].StartedAtMS < startBefore || resumed.Inflight[0].StartedAtMS > startBefore+100 {
		t.Fatalf("expected original StartedAtMS near %d, got %d", startBefore, resumed.Inflight[0].StartedAtMS)
	}
	if resumed.Inflight[0].ElapsedMS >= 250 {
		t.Fatalf("expected post-wake ElapsedMS to exclude idle wait (<250ms), got %dms", resumed.Inflight[0].ElapsedMS)
	}
	op.Done(200, false)

	afterShort, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query after short work: %v", err)
	}
	if len(afterShort.RecentSlow) != 0 {
		t.Fatalf("expected idle wait to be subtracted so short poll is not slow, got %+v", afterShort.RecentSlow)
	}

	// Case 2: Idle wait followed by real slow post-wake work must surface in
	// both Inflight (with work elapsed only) and RecentSlow.
	slowOp := rt.Begin("GET /v1/project-assistants/:id/view-follow [events]")
	slowCtx := WithObservedOperation(context.Background(), slowOp)
	endSlowWait := BeginLongPollWait(slowCtx)
	time.Sleep(520 * time.Millisecond)
	endSlowWait()
	time.Sleep(530 * time.Millisecond)

	midSlow, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query during slow post-wake work: %v", err)
	}
	if len(midSlow.Inflight) != 1 {
		t.Fatalf("expected 1 slow post-wake inflight request, got %+v", midSlow.Inflight)
	}
	if midSlow.Inflight[0].ElapsedMS < 450 || midSlow.Inflight[0].ElapsedMS >= 950 {
		t.Fatalf("expected post-wake inflight ElapsedMS to reflect ~530ms work only, got %dms", midSlow.Inflight[0].ElapsedMS)
	}
	slowOp.Done(200, false)

	afterSlow, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query after slow work: %v", err)
	}
	if len(afterSlow.RecentSlow) != 1 {
		t.Fatalf("expected 1 slow row for real post-wake work, got %+v", afterSlow.RecentSlow)
	}
	if afterSlow.RecentSlow[0].DurationMS < 500 || afterSlow.RecentSlow[0].DurationMS >= 950 {
		t.Fatalf("expected slow row duration to reflect ~530ms work only, got %.1fms", afterSlow.RecentSlow[0].DurationMS)
	}
}
