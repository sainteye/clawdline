package botsvc

import (
	"sync"
)

// callbackRuns is the callbacks this process started and is still waiting on.
type callbackRuns struct {
	mu   sync.Mutex
	runs map[string]*callbackRun
}

type callbackRun struct {
	pgid   int
	waited bool
}

func (c *callbackRuns) put(id string, pgid int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runs == nil {
		c.runs = map[string]*callbackRun{}
	}
	c.runs[id] = &callbackRun{pgid: pgid}
}

// waiting reports whether this process started id and has not reaped it.
func (c *callbackRuns) waiting(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.runs[id]
	return r != nil && !r.waited
}

func (c *callbackRuns) reaped(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.runs, id)
}

// RememberCallback marks a callback this process will wait for.
func (s *Service[R]) RememberCallback(id string, pgid int) { s.callbacks.put(id, pgid) }

// ReapCallback clears a process-local callback after it has been waited on.
func (s *Service[R]) ReapCallback(id string) { s.callbacks.reaped(id) }

// CallbackWaiting reports whether this process is still waiting for the callback.
func (s *Service[R]) CallbackWaiting(id string) bool { return s.callbacks.waiting(id) }
