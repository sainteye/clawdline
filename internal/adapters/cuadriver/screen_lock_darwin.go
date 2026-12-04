package cuadriver

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	screenLockProbeTimeout   = 1 * time.Second
	screenLockStatusCacheTTL = 2 * time.Second
)

var (
	screenLockProbe = probeDarwinScreenLocked
	screenLockNow   = time.Now
)

var screenLockStatusCache struct {
	mu       sync.Mutex
	at       time.Time
	locked   bool
	valid    bool
	inflight chan struct{}
}

// screenLocked performs a fresh, uncached screen-lock probe for security gates
// before executing computer-control actions.
func screenLocked() bool {
	return screenLockProbe()
}

// cachedScreenLocked serves high-frequency status polling (GET /v1/computer/status)
// with a short TTL and in-flight coalescing to avoid spawning /usr/sbin/ioreg
// on every poll tick while keeping status readings within 2 seconds of reality.
func cachedScreenLocked() bool {
	for {
		screenLockStatusCache.mu.Lock()
		now := screenLockNow()
		if screenLockStatusCache.valid && now.Sub(screenLockStatusCache.at) < screenLockStatusCacheTTL {
			val := screenLockStatusCache.locked
			screenLockStatusCache.mu.Unlock()
			return val
		}
		if wait := screenLockStatusCache.inflight; wait != nil {
			screenLockStatusCache.mu.Unlock()
			<-wait
			continue
		}
		done := make(chan struct{})
		screenLockStatusCache.inflight = done
		screenLockStatusCache.mu.Unlock()

		var val bool
		completed := false
		func() {
			defer func() {
				screenLockStatusCache.mu.Lock()
				if completed {
					screenLockStatusCache.locked = val
					screenLockStatusCache.at = screenLockNow()
					screenLockStatusCache.valid = true
				}
				screenLockStatusCache.inflight = nil
				close(done)
				screenLockStatusCache.mu.Unlock()
			}()
			val = screenLockProbe()
			completed = true
		}()
		return val
	}
}

func probeDarwinScreenLocked() bool {
	ctx, cancel := context.WithTimeout(context.Background(), screenLockProbeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-n", "Root", "-d1").Output()
	if err != nil {
		return false
	}
	return parseDarwinScreenLocked(string(out))
}

// parseDarwinScreenLocked checks IORegistry Root properties for macOS screen
// lock indicators. Both IOConsoleLocked and CGSSessionScreenIsLocked report Yes
// while the Lock Screen is active.
func parseDarwinScreenLocked(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		if hasIORegBoolTrue(line, `"IOConsoleLocked"`) || hasIORegBoolTrue(line, `"CGSSessionScreenIsLocked"`) {
			return true
		}
	}
	return false
}

func hasIORegBoolTrue(line, key string) bool {
	idx := strings.Index(line, key)
	if idx < 0 {
		return false
	}
	rest := strings.TrimLeft(line[idx+len(key):], " \t")
	if !strings.HasPrefix(rest, "=") {
		return false
	}
	rest = strings.TrimLeft(rest[1:], " \t")
	if !strings.HasPrefix(rest, "Yes") {
		return false
	}
	if len(rest) == len("Yes") {
		return true
	}
	next := rest[len("Yes")]
	return next == ',' || next == '}' || next == ' ' || next == '\t' || next == '\r'
}
