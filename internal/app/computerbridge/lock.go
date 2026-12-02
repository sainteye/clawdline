package computerbridge

import (
	"context"
	"fmt"
	"time"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

// CommandState is where one call is.
type CommandState string

const (
	StateQueued     CommandState = "queued"
	StateDispatched CommandState = "dispatched"
	StateCompleted  CommandState = "completed"
	StateFailed     CommandState = "failed"
	StateUnknown    CommandState = "unknown"
)

// lease is what Acquire hands back: the epochs a call was admitted under.
type lease struct {
	lockEpoch    uint64
	controlEpoch uint64
}

func (b *Bridge) holderLiveLocked() bool {
	h := b.holder
	if h == nil || h.released {
		return false
	}
	if b.inFlight > 0 {
		return true
	}
	if p := b.pending; p != nil && p.lockEpoch == h.lockEpoch {
		return true // the person, not the holder, is the one taking time
	}
	if b.opts.Now().Sub(h.lastActivityAt) >= b.opts.HolderLapse {
		return false
	}
	return b.opts.Liveness == nil || b.opts.Liveness.IsLive(h.actor)
}

func (b *Bridge) releaseHolderLocked() {
	if b.holder != nil && !b.holder.released {
		b.holder.released = true
		b.targets.reset(0)
		if p := b.pending; p != nil && p.lockEpoch == b.holder.lockEpoch {
			b.resolvePendingLocked(computer.Refuse(computer.CodeEpochMismatch, "the computer lock was released while waiting for approval"))
		}
	}
}

// acquire waits, bounded, for the lock. A lock frees only once nothing is
// dispatched, so the next holder never overlaps the last one's calls.
// The second result is true only when this call took the lock itself rather
// than reusing a lock the actor already held.
func (b *Bridge) acquire(ctx context.Context, actor computer.Actor) (lease, bool, error) {
	deadline := time.NewTimer(b.opts.LockWait)
	defer deadline.Stop()
	b.mu.Lock()
	defer b.mu.Unlock()
	waiting := false
	defer func() {
		if waiting {
			b.waiters--
		}
	}()
	for {
		if h := b.holder; h != nil && !h.released && h.actor.Same(actor) {
			h.lastActivityAt = b.opts.Now()
			return lease{h.lockEpoch, b.controlEpoch}, false, nil
		}
		if !b.holderLiveLocked() && b.inFlight == 0 {
			// Preempting a lapsed holder moves control, so any call it still
			// has queued is cancelled rather than run under the new holder.
			preempted := b.holder != nil && !b.holder.released
			b.releaseHolderLocked()
			if preempted {
				b.advanceControlLocked()
			}
			b.lockEpoch++
			now := b.opts.Now()
			b.holder = &holder{actor: actor, lockEpoch: b.lockEpoch, acquiredAt: now, lastActivityAt: now}
			b.targets.reset(b.lockEpoch)
			b.broadcastLocked()
			return lease{b.lockEpoch, b.controlEpoch}, true, nil
		}
		if !waiting {
			if b.waiters >= MaxLockWaiters {
				return lease{}, false, computer.Refuse(computer.CodeQueueFull, "too many agents are waiting for the computer")
			}
			b.waiters++
			waiting = true
		}
		ch := b.changed
		name := b.busyNameLocked()
		b.mu.Unlock()
		var err error
		select {
		case <-ch:
		case <-time.After(b.opts.HolderLapse / 4):
		case <-deadline.C:
			r := computer.Refuse(computer.CodeBusy, fmt.Sprintf("the computer is in use by %s", name))
			r.HolderName = name
			r.RetryAfterSeconds = int(b.opts.HolderLapse / time.Second)
			err = r
		case <-ctx.Done():
			err = computer.Refuse(computer.CodeTimeout, "the caller stopped waiting for the computer")
		}
		b.mu.Lock()
		if err != nil {
			return lease{}, false, err
		}
	}
}

// Release gives the lock back. A release carrying an old lock epoch is a
// no-op and never releases a newer turn's lock.
func (b *Bridge) Release(actor computer.Actor, lockEpoch uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	h := b.holder
	if h == nil || h.released || h.lockEpoch != lockEpoch || h.actor.Kind != actor.Kind || h.actor.ID != actor.ID {
		return computer.Refuse(computer.CodeEpochMismatch, "this release is for a lock that is no longer held")
	}
	b.releaseHolderLocked()
	b.advanceControlLocked()
	return nil
}

// EndTurn releases whatever lock the actor holds, whatever its epoch.
func (b *Bridge) EndTurn(actor computer.Actor) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if h := b.holder; h != nil && !h.released && h.actor.Kind == actor.Kind && h.actor.ID == actor.ID {
		b.releaseHolderLocked()
		b.advanceControlLocked()
	}
}

// busyNameLocked names whoever keeps the computer busy. A person's snapshot
// or input can be dispatched with no agent holding the lock, so a nil holder
// means the person is currently using or viewing the screen.
func (b *Bridge) busyNameLocked() string {
	if h := b.holder; h != nil {
		return h.actor.Name()
	}
	return "a person"
}
