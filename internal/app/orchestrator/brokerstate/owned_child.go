package brokerstate

import (
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/domain/session"
)

// OwnedChild is the configured Host's actual launch, before any first input.
// Open may return Row together with an error so cleanup retains its identity.
type OwnedChild struct {
	Row             session.Session
	Model           string
	ReasoningEffort string
}

func ChildCWD(r Record) string {
	if r.Worktree != nil {
		rel, err := filepath.Rel(r.Worktree.Repository, r.ProjectDir)
		if err != nil || strings.HasPrefix(rel, "..") {
			rel = "."
		}
		return filepath.Join(r.Worktree.Path, rel)
	}
	return r.ProjectDir
}
