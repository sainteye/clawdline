package model

import "time"

// Callback is the command a callback runs and what became of it.
type Callback struct {
	// CallingSessionID is the terminal Session that handed this command to the
	// daemon. Root.SessionID identifies its conversation, which can later be
	// opened in another terminal; keep the original Session for coordination.
	CallingSessionID string `json:"calling_session_id,omitempty"`
	// Daemon-created paths; these are never accepted from CallbackRequest.
	ScratchPath    string `json:"scratch_path,omitempty"`
	CachePath      string `json:"cache_path,omitempty"`
	GoCacheID      string `json:"go_cache_id,omitempty"`
	GoCacheProject string `json:"go_cache_project,omitempty"`
	GoCachePath    string `json:"go_cache_path,omitempty"`
	// NotStarted is a source-owned refusal before the launch effect; missing
	// pid/attempt files alone are never proof that no process ran.
	NotStarted bool `json:"not_started,omitempty"`
	// Intent is declared when the callback is created. An older callback with
	// no intent is treated as a wait, never as proof of heavy work.
	Intent string            `json:"intent,omitempty"`
	Argv   []string          `json:"argv"`
	Dir    string            `json:"dir"`
	Env    map[string]string `json:"env,omitempty"`
	// DaemonEnv holds the accepting daemon's fixed target variables (state
	// dir, install root, XDG dirs, port/host); never accepted from requests.
	DaemonEnv map[string]string `json:"daemon_env,omitempty"`
	// PID and PGID are the wrapper's, once it started; LeaderStart is that
	// pid's start time in Unix seconds as the kernel gave it then (sysctl on
	// macOS, /proc on Linux — no locale or time zone in it), compared before
	// any signal after a restart.
	PID         int       `json:"pid,omitempty"`
	PGID        int       `json:"pgid,omitempty"`
	LeaderStart int64     `json:"leader_start,omitempty"`
	StartedAt   time.Time `json:"started_at,omitempty"`
	// Exit is the command's exit status, or Signal what killed it. Both
	// empty on a callback still running, or one whose outcome is unknown.
	Exit   *int   `json:"exit,omitempty"`
	Signal string `json:"signal,omitempty"`
}

const CallbackIntentHeavy = "heavy"
