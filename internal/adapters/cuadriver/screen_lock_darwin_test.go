package cuadriver

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseDarwinScreenLocked(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want bool
	}{
		{
			name: "console locked",
			out:  `  "IOConsoleLocked" = Yes` + "\n",
			want: true,
		},
		{
			name: "cgs session locked inline",
			out:  `  "IOConsoleUsers" = ({"kCGSSessionOnConsoleKey"=Yes,"CGSSessionScreenIsLocked"=Yes,"kCGSSessionUserIDKey"=501})`,
			want: true,
		},
		{
			name: "unlocked",
			out:  `  "IOConsoleLocked" = No` + "\n" + `  "IOConsoleUsers" = ({"kCGSSessionOnConsoleKey"=Yes,"CGSSessionScreenIsLocked"=No})`,
			want: false,
		},
		{
			name: "missing keys",
			out:  `  "IOConsoleUsers" = ({"kCGSSessionOnConsoleKey"=Yes})`,
			want: false,
		},
		{
			name: "prefix must not match",
			out:  `  "IOConsoleLocked" = Yesterday`,
			want: false,
		},
		{
			name: "empty",
			out:  "",
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseDarwinScreenLocked(tc.out); got != tc.want {
				t.Fatalf("parseDarwinScreenLocked() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCachedScreenLockedCoalescesExpiresAndLeavesSecurityGateUncached(t *testing.T) {
	origProbe := screenLockProbe
	origNow := screenLockNow
	resetCache := func() {
		screenLockStatusCache.mu.Lock()
		screenLockStatusCache.valid = false
		screenLockStatusCache.locked = false
		screenLockStatusCache.at = time.Time{}
		screenLockStatusCache.inflight = nil
		screenLockStatusCache.mu.Unlock()
	}
	resetCache()
	t.Cleanup(func() {
		screenLockProbe = origProbe
		screenLockNow = origNow
		resetCache()
	})

	var nowMu sync.Mutex
	now := time.Unix(1700000000, 0)
	screenLockNow = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	var calls atomic.Int32
	var locked atomic.Bool
	gate := make(chan struct{})
	firstEntered := make(chan struct{})
	screenLockProbe = func() bool {
		if calls.Add(1) == 1 {
			close(firstEntered)
			<-gate
		}
		return locked.Load()
	}

	// Concurrent readers coalesce into a single probe.
	var wg sync.WaitGroup
	results := make([]bool, 6)
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = cachedScreenLocked()
		}(i)
	}
	<-firstEntered
	close(gate)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("coalesced probe calls = %d, want 1", got)
	}
	// Within TTL, cachedScreenLocked returns without re-probing.
	locked.Store(true)
	if cachedScreenLocked() != false {
		t.Fatalf("expected cached false within TTL")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("probe calls within TTL = %d, want 1", got)
	}
	// Security gate ScreenLocked() must ALWAYS probe live, ignoring cache.
	if !ScreenLocked() {
		t.Fatalf("expected uncached ScreenLocked() to observe locked=true immediately")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("probe calls after uncached ScreenLocked() = %d, want 2", got)
	}
	// Advancing clock past TTL expires the status cache.
	nowMu.Lock()
	now = now.Add(screenLockStatusCacheTTL + time.Millisecond)
	nowMu.Unlock()
	if !cachedScreenLocked() {
		t.Fatalf("expected cachedScreenLocked() to observe locked=true after TTL expiry")
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("probe calls after TTL expiry = %d, want 3", got)
	}
}
