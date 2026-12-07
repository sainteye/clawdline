package ledger

// SquadLaunch is the pending intent persisted before a terminal opens.
// ActorCapability is returned once for a private launch file; only its digest
// is kept in SQLite. It must not be logged or returned to a browser.
type SquadLaunch struct {
	ID              string
	SnapshotID      string
	ActorCapability string
}

type SquadActor struct {
	LaunchID       string
	SnapshotID     string
	TerminalID     string
	ConversationID string
	DefinitionID   string
	ScopeID        string
}
