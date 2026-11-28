package projects

import (
	"os"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
)

// claudeProjectDirs includes the older full name when Claude Code would use
// a shortened name today. Both directories can contain history after an upgrade.
func claudeProjectDirs(home, path string) []string {
	base := filepath.Join(transcript.ClaudeConfigDir(home), "projects")
	current, legacy := transcript.ClaudeProjectSlugs(path)
	dirs := []string{filepath.Join(base, current)}
	if legacy != current {
		dirs = append(dirs, filepath.Join(base, legacy))
	}
	return dirs
}

// Recorded is whether the assistant's own record of conversation id is on
// disk for place: Claude's transcript in the place's project folder, or
// Codex's rollout file anywhere under its sessions tree.
//
// It is what a resume of an archived conversation is admitted on. The past
// list (ClaudePast, CodexPast) stops at the newest few hundred conversations
// of a directory, and a conversation archived months ago in a busy one has
// fallen off it while its transcript is still there to resume.
func Recorded(place Place, assistant, id string) bool {
	id, ok := SessionName(id)
	if !ok || place.Path == "" {
		return false
	}
	h := home()
	if h == "" {
		return false
	}
	switch assistant {
	case "", AssistantClaude:
		for _, dir := range claudeProjectDirs(h, place.Path) {
			st, err := os.Stat(filepath.Join(dir, id+".jsonl"))
			if err == nil && st.Mode().IsRegular() {
				return true
			}
		}
	case AssistantCodex:
		return transcript.CodexPath(h, id) != ""
	case AssistantAntigravity:
		path, ok := transcript.AntigravityPath(h, id)
		if !ok {
			return false
		}
		st, err := os.Stat(path)
		return err == nil && st.Mode().IsRegular()
	}
	return false
}
