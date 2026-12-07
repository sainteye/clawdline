package cloud

import (
	"context"
	"sync"
	"time"
)

// rosterCache singleflights the active device-roster refresh used by terminal
// authority and Session content reads, keeping its own lock separate from
// Link.mu and terminals.mu.
type rosterCache struct {
	mu       sync.Mutex
	readAt   time.Time
	readErr  error
	wait     chan struct{}
	failures int
}

func (c *rosterCache) reset() {
	c.mu.Lock()
	c.readAt = time.Time{}
	c.mu.Unlock()
}

// read returns nil when a roster refresh succeeded within
// CloudTerminalRosterRefreshLimit, deduplicating concurrent callers behind one
// bounded fetch.
func (c *rosterCache) read(
	nowFn func() time.Time,
	refresh func(context.Context) error,
	logf func(string, ...any),
) error {
	now := nowFn()
	c.mu.Lock()
	if !c.readAt.IsZero() {
		age := now.Sub(c.readAt)
		if c.readErr == nil && age < CloudTerminalRosterRefreshLimit*time.Second {
			c.mu.Unlock()
			return nil
		}
		if err := c.readErr; err != nil && age < CloudTerminalRosterRetrySecondsLimit*time.Second {
			c.mu.Unlock()
			return err
		}
	}
	if wait := c.wait; wait != nil {
		c.mu.Unlock()
		select {
		case <-wait:
		case <-time.After(CloudTerminalRosterDeadlineLimit * time.Second):
			return errRosterReadWait
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.readErr != nil {
			return c.readErr
		}
		if nowFn().Sub(c.readAt) >= CloudTerminalRosterRefreshLimit*time.Second {
			return errRosterReadWait
		}
		return nil
	}
	wait := make(chan struct{})
	c.wait = wait
	c.mu.Unlock()
	// A successful read is as fresh as the moment it began, which is all it
	// can prove about a revocation. A failed one is dated from when it failed
	// and is retried CloudTerminalRosterRetrySecondsLimit later.
	started := nowFn()
	ctx, cancel := context.WithTimeout(context.Background(), CloudTerminalRosterDeadlineLimit*time.Second)
	err := refresh(ctx)
	cancel()
	c.mu.Lock()
	c.readAt, c.readErr = started, err
	if err != nil {
		c.readAt = nowFn()
	}
	startedFailing := err != nil && c.failures == 0
	recovered := err == nil && c.failures > 0
	failures := c.failures
	if err != nil {
		c.failures++
	} else {
		c.failures = 0
	}
	c.wait = nil
	close(wait)
	c.mu.Unlock()
	if startedFailing && logf != nil {
		logf("cloud: the device roster could not be read, so Cloud terminals pause (refused as terminal_busy, not revoked) and Session reads are refused until it can: %v", err)
	} else if recovered && logf != nil {
		logf("cloud: the device roster is readable again after %d failed reads", failures)
	}
	return err
}
