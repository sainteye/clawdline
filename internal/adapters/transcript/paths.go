package transcript

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
)

// ClaudePath is where Claude Code keeps one conversation's record.
// Older records can still be in the unshortened directory after an upgrade.
func ClaudePath(home, cwd, conversationID string) string {
	return ClaudePathInConfig(ClaudeConfigDir(home), cwd, conversationID)
}

// ClaudePathInConfig resolves a conversation within an already selected Claude configuration.
func ClaudePathInConfig(configDir, cwd, conversationID string) string {
	current, legacy := ClaudeProjectSlugs(cwd)
	base := filepath.Join(configDir, "projects")
	name := conversationID + ".jsonl"
	path := filepath.Join(base, current, name)
	if current != legacy {
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
			return path
		}
		old := filepath.Join(base, legacy, name)
		if st, err := os.Stat(old); err == nil && st.Mode().IsRegular() {
			return old
		}
	}
	return path
}

// ClaudeProjectSlugs returns the current on-disk name and the older, full
// name. They are identical for short working directories.
func ClaudeProjectSlugs(cwd string) (current, legacy string) {
	legacy = ProjectSlug(cwd)
	// Claude Code keeps the first 200 encoded characters and adds the
	// magnitude of a signed 32-bit hash of the original UTF-16 path.
	const prefixLength = 200
	if len(legacy) <= prefixLength {
		return legacy, legacy
	}
	var hash int32
	for _, unit := range utf16.Encode([]rune(cwd)) {
		hash = 31*hash + int32(unit)
	}
	magnitude := int64(hash)
	if magnitude < 0 {
		magnitude = -magnitude
	}
	return legacy[:prefixLength] + "-" + strconv.FormatInt(magnitude, 36), legacy
}

// ClaudeConfigDir is the Claude configuration visible to this daemon. A
// different user's or process's unconfigured directory is never searched.
func ClaudeConfigDir(home string) string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(home, ".claude")
}

// CodexPath finds the rollout file for a thread.
//
// Codex files a session under the date it started and puts the id in the name,
// so there is nothing to compute: the tree is walked until the id is found.
func CodexPath(home, sessionID string) string {
	root := filepath.Join(home, ".codex", "sessions")
	var found string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, sessionID+".jsonl") {
			found = path
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// CodexArchivedPath finds the rollout file of a thread Codex has archived.
// Codex moves an archived thread's rollout, under the same name, into one
// flat folder; a compressed one (.jsonl.zst) is not a transcript this daemon
// reads, and is not found.
func CodexArchivedPath(home, sessionID string) string {
	matches, _ := filepath.Glob(filepath.Join(home, ".codex", "archived_sessions", "rollout-*-"+sessionID+".jsonl"))
	if len(matches) == 0 {
		return ""
	}
	return matches[0]
}
