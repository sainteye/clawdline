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
	started := make(chan struct{})
	gate := make(chan struct{})
	refresh := func(context.Context) error {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-gate
		return nil
	}

	// Concurrent callers share one singleflight refresh: start the first caller
	// and wait until it enters refresh (c.wait != nil) before releasing peers.
	const callers = 6
	errs := make(chan error, callers)
	go func() {
		errs <- cache.read(clock, refresh, nil)
	}()
	<-started
	var entered atomic.Int32
	for i := 1; i < callers; i++ {
		go func() {
			entered.Add(1)
			errs <- cache.read(clock, refresh, nil)
		}()
	}
	deadline := time.Now().Add(time.Second)
	for entered.Load() < callers-1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(15 * time.Millisecond)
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

func TestRosterCacheWaitTimeoutAndStaleAfterWait(t *testing.T) {
	// 1. A waiter whose in-flight refresh exceeds CloudTerminalRosterDeadlineLimit
	// returns errRosterReadWait independently without hanging.
	var timeoutCache rosterCache
	started := make(chan struct{})
	release := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- timeoutCache.read(time.Now, func(context.Context) error {
			close(started)
			<-release
			return nil
		}, nil)
	}()
	<-started
	waitErr := timeoutCache.read(time.Now, func(context.Context) error {
		t.Error("waiter must not start a duplicate refresh")
		return nil
	}, nil)
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first refresh failed: %v", err)
	}
	if !errors.Is(waitErr, errRosterReadWait) {
		t.Fatalf("timed-out waiter = %v, want errRosterReadWait", waitErr)
	}

	// 2. A waiter that wakes up to a result already older than CloudTerminalRosterRefreshLimit
	// relative to its own entry timestamp returns errRosterReadWait.
	var staleCache rosterCache
	var mu sync.Mutex
	now := time.Unix(2000, 0)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	staleStarted := make(chan struct{})
	staleRelease := make(chan struct{})
	staleFirstDone := make(chan error, 1)
	go func() {
		staleFirstDone <- staleCache.read(clock, func(context.Context) error {
			close(staleStarted)
			<-staleRelease
			return nil
		}, nil)
	}()
	<-staleStarted
	mu.Lock()
	now = now.Add(CloudTerminalRosterRefreshLimit * time.Second)
	mu.Unlock()
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- staleCache.read(clock, func(context.Context) error {
			t.Error("waiter must join existing flight")
			return nil
		}, nil)
	}()
	time.Sleep(15 * time.Millisecond)
	close(staleRelease)
	if err := <-staleFirstDone; err != nil {
		t.Fatalf("stale-test first refresh failed: %v", err)
	}
	if err := <-waitDone; !errors.Is(err, errRosterReadWait) {
		t.Fatalf("stale-after-wait = %v, want errRosterReadWait", err)
	}
}
