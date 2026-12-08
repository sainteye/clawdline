package model

// WorktreeEffect is the durable outbox payload for creating a task's isolated
// git worktree.
type WorktreeEffect struct {
	Repository string `json:"repository"`
	Path       string `json:"path"`
	Branch     string `json:"branch"`
	Base       string `json:"base"`
	Detached   bool   `json:"detached,omitempty"`
}
