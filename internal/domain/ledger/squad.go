package ledger

import "errors"

// MaxSquadRecoveryRows is one inventory pass's pending-intent scan budget.
const MaxSquadRecoveryRows = 256

var (
	ErrSquadSnapshotTooLarge = errors.New("squad_snapshot_too_large")
	ErrSquadLaunchUnknown    = errors.New("squad_launch_unknown")
)

// SquadLaunch is the pending intent persisted before a terminal opens.
// ActorCapability is returned once for a private launch file; only its digest
// is kept in SQLite. It must not be logged or returned to a browser.
type SquadLaunch struct {
	ID              string
	SnapshotID      string
	ActorCapability string
}

type PendingSquadLaunch struct {
	ID         string
	TerminalID string
	CreatedAt  int64
}

type SquadActor struct {
	LaunchID       string
	SnapshotID     string
	TerminalID     string
	ConversationID string
	DefinitionID   string
	ScopeID        string
}
