package model

type State string

const (
	StateQueued      State = "queued"
	StateSpawning    State = "spawning"
	StateBriefed     State = "briefed"
	StateSuccess     State = "success"
	StateFailure     State = "failure"
	StateTimeout     State = "timeout"
	StateCancelled   State = "cancelled"
	StateSpawnFailed State = "spawn_failed"
)

// Terminal reports whether a state is one nothing moves out of.
func (s State) Terminal() bool {
	switch s {
	case StateSuccess, StateFailure, StateTimeout, StateCancelled, StateSpawnFailed:
		return true
	}
	return false
}

type LandingState string

const (
	LandingPending       LandingState = "pending"
	LandingLanded        LandingState = "landed"
	LandingIncorporated  LandingState = "incorporated"
	LandingAbandoned     LandingState = "abandoned"
	LandingNothingToLand LandingState = "nothing_to_land"
)

type Obligation string

const (
	ObligationLive     Obligation = "pending_live"
	ObligationOrphaned Obligation = "pending_orphaned"
	ObligationUnknown  Obligation = "pending_unknown"
)

// RootRef is the session this task was dispatched by.
type RootRef struct {
	SessionID  string `json:"session_id"`
	Assistant  string `json:"assistant"`
	ProjectDir string `json:"project_dir"`
	Label      string `json:"label"`
	PollOnly   bool   `json:"poll_only"`
}
