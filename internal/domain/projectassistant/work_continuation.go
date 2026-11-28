package projectassistant

import "time"

const (
	// MaxWorkContinuations caps how often a Bot can resume one worker.
	MaxWorkContinuations = 3
	// WorkDispatcherWaitLimit caps idle time after a worker reports.
	WorkDispatcherWaitLimit = 15 * time.Minute
)
