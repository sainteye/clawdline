package ledger

import "time"

// RootLanding is a repository landing recorded for a work item.
type RootLanding struct {
	ID           string
	WorkID       string
	SessionID    string
	Repository   string
	Target       string
	Commit       string
	TargetCommit string
	Remote       string
	RemoteCommit string
	RecordedAt   time.Time
}
