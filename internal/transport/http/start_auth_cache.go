package http

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
)

// MaxSignInCheckAgeSeconds is how long a proven signed-in CLI check is reused
// before running `claude auth status` or `codex login status` again
// (`places.sign_in_check_age_seconds`). Signed-out and unknown results are
// never cached so signing in lets the next start proceed immediately.
const MaxSignInCheckAgeSeconds = 300

type fileStatStamp struct {
	exists bool
	size   int64
	mod    int64
}

func statStamp(path string) fileStatStamp {
	if path == "" {
		return fileStatStamp{}
	}
	st, err := os.Stat(path)
	if err != nil {
		return fileStatStamp{}
	}
	return fileStatStamp{exists: true, size: st.Size(), mod: st.ModTime().UnixNano()}
}

// signInBinaryStamp identifies both the assistant binary and the active
// profile/credential files visible on disk. Note: macOS Keychain-backed OAuth
// tokens have no stat-able file, so Keychain logout still relies on the TTL
// or the CLI's own prompt if started before expiry.
type signInBinaryStamp struct {
	path      string
	size      int64
	mod       int64
	home      string
	configDir string
	credA     fileStatStamp
	credB     fileStatStamp
}

type signInCacheEntry struct {
	stamp signInBinaryStamp
	at    time.Time
}

// signInCheckCache holds the most recent proven signed-in check per CLI
// assistant on one Server (at most two keys: claude and codex).
type signInCheckCache struct {
	mu    sync.Mutex
	known map[string]signInCacheEntry
	now   func() time.Time
}

func (c *signInCheckCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *signInCheckCache) isFreshSignedIn(assistant string, stamp signInBinaryStamp) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.known[assistant]
	if !ok || entry.stamp != stamp {
		return false
	}
	return c.clock().Sub(entry.at) < MaxSignInCheckAgeSeconds*time.Second
}

func (c *signInCheckCache) recordSignedIn(assistant string, stamp signInBinaryStamp) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known == nil {
		c.known = map[string]signInCacheEntry{}
	}
	c.known[assistant] = signInCacheEntry{stamp: stamp, at: c.clock()}
}

func (c *signInCheckCache) forget(assistant string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.known, assistant)
}

func resolveAssistantBinary(assistant string) (string, signInBinaryStamp) {
	name := "claude"
	if assistant == projects.AssistantCodex {
		name = "codex"
	}
	path, err := exec.LookPath(name)
	if err != nil {
		home, _ := os.UserHomeDir()
		for _, dir := range []string{home + "/.local/bin", home + "/.claude/local", "/opt/homebrew/bin", "/usr/local/bin"} {
			candidate := filepath.Join(dir, name)
			if st, statErr := os.Stat(candidate); statErr == nil && st.Mode()&0111 != 0 {
				path = candidate
				break
			}
		}
	}
	if path == "" {
		return "", signInBinaryStamp{}
	}
	home, _ := os.UserHomeDir()
	stamp := signInBinaryStamp{path: path, home: home}
	if st, err := os.Stat(path); err == nil {
		stamp.size = st.Size()
		stamp.mod = st.ModTime().UnixNano()
	}
	if assistant == projects.AssistantCodex {
		codexHome := os.Getenv("CODEX_HOME")
		if codexHome == "" && home != "" {
			codexHome = filepath.Join(home, ".codex")
		}
		stamp.configDir = codexHome
		if codexHome != "" {
			stamp.credA = statStamp(filepath.Join(codexHome, "auth.json"))
			stamp.credB = statStamp(filepath.Join(codexHome, "config.toml"))
		}
	} else {
		claudeDir := os.Getenv("CLAUDE_CONFIG_DIR")
		if claudeDir == "" && home != "" {
			claudeDir = filepath.Join(home, ".claude")
		}
		stamp.configDir = claudeDir
		if claudeDir != "" {
			stamp.credA = statStamp(filepath.Join(claudeDir, ".credentials.json"))
		}
		if home != "" {
			stamp.credB = statStamp(filepath.Join(home, ".claude.json"))
		}
	}
	return path, stamp
}

func assistantHasDirectCredentials(assistant string) bool {
	if assistant == projects.AssistantClaude {
		return os.Getenv("ANTHROPIC_API_KEY") != "" ||
			os.Getenv("ANTHROPIC_AUTH_TOKEN") != "" ||
			os.Getenv("CLAUDE_CODE_USE_BEDROCK") != "" ||
			os.Getenv("CLAUDE_CODE_USE_VERTEX") != "" ||
			os.Getenv("CLAUDE_CODE_USE_FOUNDRY") != ""
	}
	return assistant == projects.AssistantCodex && os.Getenv("OPENAI_API_KEY") != ""
}

func probeAssistantSignIn(parent context.Context, assistant, path string) (needsSignIn, provenSignedIn bool) {
	args := []string{"auth", "status", "--json"}
	if assistant == projects.AssistantCodex {
		args = []string{"login", "status"}
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, path, args...)
	command.Env = append(os.Environ(), "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	if ctx.Err() != nil {
		return false, false
	}
	if assistant == projects.AssistantCodex {
		combined := strings.TrimSpace(stdout.String() + stderr.String())
		if err == nil {
			return false, strings.Contains(strings.ToLower(combined), "logged in")
		}
		return combined == "Not logged in", false
	}
	raw := bytes.TrimSpace(stdout.Bytes())
	if len(raw) == 0 {
		raw = bytes.TrimSpace(stderr.Bytes())
	}
	var status struct {
		LoggedIn    *bool  `json:"loggedIn"`
		APIProvider string `json:"apiProvider"`
	}
	if json.Unmarshal(raw, &status) != nil || status.LoggedIn == nil {
		return false, false
	}
	if *status.LoggedIn {
		return false, true
	}
	return status.APIProvider == "firstParty", false
}

func (s *Server) assistantNeedsSignIn(parent context.Context, assistant string) bool {
	if projects.OwnedAssistant(assistant) || assistantHasDirectCredentials(assistant) {
		return false
	}
	path, stamp := resolveAssistantBinary(assistant)
	if path == "" {
		return false
	}
	if s != nil && s.signInChecks.isFreshSignedIn(assistant, stamp) {
		return false
	}
	needs, signedIn := probeAssistantSignIn(parent, assistant, path)
	if s != nil {
		if signedIn {
			s.signInChecks.recordSignedIn(assistant, stamp)
		} else {
			s.signInChecks.forget(assistant)
		}
	}
	return needs
}
