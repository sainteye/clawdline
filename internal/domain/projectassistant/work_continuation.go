package projectassistant

import "time"

const (
	// MaxWorkContinuations caps how often a Bot can resume one worker.
	MaxWorkContinuations = 3
	// WorkDispatcherWaitLimit caps idle time after a worker reports, so an
	// abandoned worker does not hold its Session and worktree forever. The
	// task's own timeout usually ends the wait first.
	WorkDispatcherWaitLimit = 24 * time.Hour
)
