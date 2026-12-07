package resourcesvc

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// WorktreeRoot is where isolated checkouts go.
//
// Under this daemon's own state directory, not the Swift app's
// `~/Library/Application Support/Clawdline/worktrees`: two brokers sharing one
// worktrees root would each prune the other's checkouts, and `git worktree
// prune` does not ask who made something.
func WorktreeRoot(stateDir string) string { return filepath.Join(stateDir, "worktrees") }

// worktreePath is `<root>/<slug>/<task id>`, with the Swift app's slug so a
// person reading two machines sees the same name: the repository's basename,
// lowercased and punctuation-flattened, then eight hex of its canonical path.
func WorktreePath(stateDir, repo, taskID string) string {
	return filepath.Join(WorktreeRoot(stateDir), RepoSlug(repo), taskID)
}

// RepoSlug is the directory name a repository's checkouts live under.
func RepoSlug(repo string) string {
	canonical := repo
	if resolved, err := filepath.EvalSymlinks(repo); err == nil {
		canonical = resolved
	}
	base := strings.ToLower(filepath.Base(canonical))
	flat := make([]rune, 0, len(base))
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			flat = append(flat, r)
		} else {
			flat = append(flat, '-')
		}
	}
	name := string(flat)
	if len(name) > 32 {
		name = name[:32]
	}
	if name == "" {
		name = "repo"
	}
	sum := sha256.Sum256([]byte(canonical))
	return name + "-" + hex.EncodeToString(sum[:])[:8]
}

// BranchName is the delivery branch an isolated task is given.
func BranchName(taskID string) string { return "clawdline/task/" + taskID }

func DirExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
