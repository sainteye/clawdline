// Package shellenv resolves a Bot's developer tool path from the account shell.
package shellenv

import (
	"context"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/terminal/owned"
	"github.com/sainteye/clawdline/internal/app/ports"
)

const (
	ProbeMillisecondsLimit = 2000
	ProbeBytesLimit        = 64 << 10
	CacheSecondsLimit      = 300
	CacheRowsLimit         = 1
	FishConfigEntriesLimit = 128
)

type sample struct {
	probe
	fingerprint [32]byte
	at          time.Time
	elapsed     time.Duration
}

type probe struct {
	path, configDir string
	state           ports.BotShellState
	bytes           int64
}

type flight struct {
	done chan struct{}
	path string
}

// Resolver caches one observation for the daemon's account. Concurrent callers
// share a probe even if one caller stops waiting.
type Resolver struct {
	machine owned.Machine
	timeout time.Duration
	mu      sync.Mutex
	last    sample
	pending *flight
}

func New(machine owned.Machine) *Resolver {
	return &Resolver{machine: machine, timeout: ProbeMillisecondsLimit * time.Millisecond}
}

func (r *Resolver) Path(ctx context.Context) string {
	if ctx.Err() != nil {
		return ""
	}
	r.mu.Lock()
	pending := r.pending
	if pending == nil {
		pending = &flight{done: make(chan struct{})}
		r.pending = pending
		go r.refresh(pending, r.last)
	}
	r.mu.Unlock()
	wait, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	select {
	case <-pending.done:
		return pending.path
	case <-wait.Done():
		return ""
	}
}

func (r *Resolver) Observe() ports.BotShellObservation {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last.at.IsZero() {
		return ports.BotShellObservation{}
	}
	return ports.BotShellObservation{State: r.last.state, Milliseconds: r.last.elapsed.Milliseconds(), Bytes: r.last.bytes, Samples: CacheRowsLimit, Age: time.Since(r.last.at)}
}

func (r *Resolver) refresh(pending *flight, previous sample) {
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	result := r.load(ctx, previous)
	r.mu.Lock()
	r.last = result
	pending.path = result.path
	r.pending = nil
	close(pending.done)
	r.mu.Unlock()
}
