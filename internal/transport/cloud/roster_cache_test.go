package cloud

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRosterCacheSingleflightAndTTL(t *testing.T) {
	var cache rosterCache
	now := time.Unix(1000, 0)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	var calls atomic.Int32
	gate := make(chan struct{})
	refresh := func(context.Context) error {
		calls.Add(1)
		<-gate
		return nil
	}

	// Concurrent callers share one singleflight refresh.
	const callers = 6
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			errs <- cache.read(clock, refresh, nil)
		}()
	}
	time.Sleep(10 * time.Millisecond)
	close(gate)
	for i := 0; i < callers; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("unexpected singleflight error: %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected exactly 1 refresh call, got %d", calls.Load())
	}

	// Within TTL, cached success avoids refetching.
	advance(time.Second)
	if err := cache.read(clock, func(context.Context) error { calls.Add(1); return nil }, nil); err != nil {
		t.Fatalf("cached read failed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected cached read without refetch, got %d calls", calls.Load())
	}

	// After TTL expires, a failure is cached for RetrySecondsLimit and logged once per streak.
	advance(CloudTerminalRosterRefreshLimit * time.Second)
	var logs int
	failErr := errors.New("api down")
	if err := cache.read(clock, func(context.Context) error { calls.Add(1); return failErr }, func(string, ...any) { logs++ }); !errors.Is(err, failErr) {
		t.Fatalf("expected failErr, got %v", err)
	}
	if logs != 1 {
		t.Fatalf("expected 1 streak-start log, got %d", logs)
	}
	// Cached failure within retry window does not refetch.
	if err := cache.read(clock, func(context.Context) error { calls.Add(1); return nil }, func(string, ...any) { logs++ }); !errors.Is(err, failErr) {
		t.Fatalf("expected cached failErr, got %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected no refetch inside failure retry window, got %d calls", calls.Load())
	}

	// After retry window, recovery logs once and resets failure count.
	advance(CloudTerminalRosterRetrySecondsLimit * time.Second)
	if err := cache.read(clock, func(context.Context) error { calls.Add(1); return nil }, func(string, ...any) { logs++ }); err != nil {
		t.Fatalf("expected recovery nil, got %v", err)
	}
	if logs != 2 || calls.Load() != 3 {
		t.Fatalf("expected recovery log and 3 total calls, got logs=%d calls=%d", logs, calls.Load())
	}
}
