package schedule

import "time"

// FileRecord is one stored schedule and this daemon's facts about it.
type FileRecord struct {
	ID        string
	Body      []byte
	FirstSeen time.Time
	// LastFire is the latest occurrence already decided: run, skipped because a
	// run was still working, or missed.
	LastFire   time.Time
	LastMissed time.Time
	CloudClock bool
}

// RunRecord is one task a schedule made, joined to the task's own record.
type RunRecord struct {
	TaskID     string
	ScheduleID string
	Created    time.Time
	Fire       time.Time
	How        string
	State      string
	Assistant  string
	ProjectDir string
	Summary    string
	// What the broker's record says of the run's child, read from the same
	// row: the tab it opened, the conversation a reading bound in that tab
	// (orchestrator.Record.ChildConversationID), where the child worked
	// ("none" is the project directory itself) and when the run ended.
	// Empty when the record does not say.
	TerminalID     string
	ConversationID string
	Isolation      string
	FinishedAt     time.Time
	// ConversationArchivedAt is when the broker archived that conversation
	// in its assistant's own list (orchestrator.Record
	// .ChildConversationArchivedAt); zero when it did not.
	ConversationArchivedAt time.Time
}
