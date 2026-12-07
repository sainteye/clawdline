package brokerstate

import (
	"context"
	"time"
)

// Pulse is what one pass did, for /v1/diagnostics.
type Pulse struct {
	At        time.Time
	Watched   int
	Settled   int
	Notes     int
	Notices   int
	TimedOut  int
	SpawnFail int
	// Unreadable is how many stored rows this pass could not decode (D05 ②).
	// They are not watched — nothing about them can be — and they are not
	// silent either: the count is here, and each one is listed by the task
	// list and the inventory.
	Unreadable int
	// NotesRefused is how many progress.json bodies this pass refused for
	// good: too long, empty, or not signed by the task (G34). Each is also one
	// `task.progress.refused` event, once per distinct body.
	NotesRefused int
	// Closed is how many child sessions this pass closed after judging them
	// spawn_failed on positive evidence (D11), or after their linger (#26).
	Closed int
	// Recovered is how many effects a dead broker left unfinished that this
	// pass settled — run once, or recorded as unknown (effects.go).
	Recovered int
	// Todos is how many session to-dos this pass moved: made or followed on
	// the first pass, handed off, returned or dropped on a reading (todos.go).
	Todos int
	// Nudged is how many children this pass typed their one nudge, for
	// sitting idle after their briefing without signing (stall.go).
	Nudged int
	// Stalled counts unsigned children and Bot workers ended for inactivity.
	Stalled int
	// Landed is how many pending landings this pass recorded as landed because
	// their delivery branch had been merged into the target (landing_detect.go).
	Landed int
	// RootDialogs is how many Feature Roots left at a dialog this pass
	// settled: briefed once the person answered it, or failed because the tab
	// was left or closed (root_dialog.go).
	RootDialogs int
	// HandoffBoards counts delivered handoffs whose receiver began a turn and
	// whose captured Board responsibilities moved in the same transaction.
	HandoffBoards int
	// StuckOpenings is how many Root Assignments left at terminal_opened, or
	// handoffs left at opening, this pass judged failed (stuck_opening.go).
	StuckOpenings int
	// StoreErr is why the pass could not read the store, when it could not.
	// A pass that read nothing because it could not read is not a pass that
	// found nothing, and the two must not look alike from outside.
	StoreErr string
}

// ItermCloser is a launcher that can close a child's iTerm2 session by the id
// iTerm2 gave it, ending the child's job in it first when that job began
// before startedBefore (terminal.Launcher on macOS). It is asked for rather
// than required: the launcher port is shared with the start route, which
// closes nothing.
type ItermCloser interface {
	CloseITermChild(ctx context.Context, id string, startedBefore time.Time) (bool, error)
}
