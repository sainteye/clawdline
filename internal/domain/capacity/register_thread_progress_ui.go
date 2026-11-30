package capacity

// The thread page's progress card (web/console/src/project-assistants/thread-progress.ts).
func threadProgressUIBounds() []Entry {
	return []Entry{
		// A running clone with no new step for this long is marked possibly stuck.
		{Name: "console.thread_progress_stuck_seconds", Class: Cache, Unit: Seconds, Limit: 300, AtLimit: Expire, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon},
		// Steps listed under the card; the rest wait behind "show all".
		{Name: "console.thread_progress_recent_steps", Class: Buffer, Unit: Rows, Limit: 3, AtLimit: Coalesce, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon},
	}
}
