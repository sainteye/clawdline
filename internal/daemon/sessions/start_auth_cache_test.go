//go:build darwin || linux

package sessions

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestSessionSignInCheckCachesOnlyProvenSignedIn(t *testing.T) {
	dir := t.TempDir()
	countFile := filepath.Join(dir, "count")
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("CLAUDE_CODE_USE_BEDROCK", "")
	t.Setenv("CLAUDE_CODE_USE_VERTEX", "")
	t.Setenv("CLAUDE_CODE_USE_FOUNDRY", "")
	t.Setenv("OPENAI_API_KEY", "")

	writeCLI := func(name, body string) {
		t.Helper()
		script := "#!/bin/sh\nprintf x >> " + countFile + "\n" + body + "\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	calls := func() int {
		b, _ := os.ReadFile(countFile)
		return len(b)
	}

	now := time.Now()
	s := &sessionCore{}
	s.signInChecks.now = func() time.Time { return now }

	// Signed-out must never be cached.
	writeCLI("claude", `echo '{"loggedIn":false,"apiProvider":"firstParty"}'; exit 1`)
	if !s.assistantNeedsSignIn(context.Background(), projects.AssistantClaude) {
		t.Fatal("signed-out claude should require sign-in")
	}
	if !s.assistantNeedsSignIn(context.Background(), projects.AssistantClaude) {
		t.Fatal("signed-out claude must still require sign-in on retry")
	}
	if got := calls(); got != 2 {
		t.Fatalf("signed-out calls = %d, want 2", got)
	}

	// Signing in proceeds immediately and caches the positive result.
	writeCLI("claude", `echo '{"loggedIn":true,"apiProvider":"firstParty"}'; exit 0`)
	if s.assistantNeedsSignIn(context.Background(), projects.AssistantClaude) {
		t.Fatal("signed-in claude should be launchable")
	}
	if s.assistantNeedsSignIn(context.Background(), projects.AssistantClaude) {
		t.Fatal("cached signed-in claude should be launchable")
	}
	if got := calls(); got != 3 {
		t.Fatalf("calls after positive cache hit = %d, want 3", got)
	}

	// Expiring past httptransport.MaxSignInCheckAgeSeconds re-probes.
	now = now.Add((httptransport.MaxSignInCheckAgeSeconds + 1) * time.Second)
	if s.assistantNeedsSignIn(context.Background(), projects.AssistantClaude) {
		t.Fatal("re-probed signed-in claude should be launchable")
	}
	if got := calls(); got != 4 {
		t.Fatalf("calls after TTL expiry = %d, want 4", got)
	}

	// Replacing the binary (different size) invalidates the cache immediately.
	writeCLI("claude", `echo '{"loggedIn":false,"apiProvider":"firstParty"}'; exit 1 # updated binary`)
	if !s.assistantNeedsSignIn(context.Background(), projects.AssistantClaude) {
		t.Fatal("replaced signed-out binary must not hit stale positive cache")
	}
	if got := calls(); got != 5 {
		t.Fatalf("calls after binary replacement = %d, want 5", got)
	}

	// Codex credential file change & CODEX_HOME switch invalidate cache;
	// exit-0 with empty/unknown output must never be cached.
	codexHome := filepath.Join(dir, "codex-a")
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	authFile := filepath.Join(codexHome, "auth.json")
	if err := os.WriteFile(authFile, []byte(`{"token":"a"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", codexHome)

	writeCLI("codex", `exit 0`)
	if s.assistantNeedsSignIn(context.Background(), projects.AssistantCodex) {
		t.Fatal("unknown exit-0 codex should remain launchable")
	}
	if s.assistantNeedsSignIn(context.Background(), projects.AssistantCodex) {
		t.Fatal("unknown exit-0 codex should remain launchable")
	}
	if got := calls(); got != 7 {
		t.Fatalf("empty exit-0 codex was cached: calls = %d, want 7", got)
	}

	writeCLI("codex", `echo 'Logged in using ChatGPT' >&2; exit 0`)
	if s.assistantNeedsSignIn(context.Background(), projects.AssistantCodex) {
		t.Fatal("signed-in codex should be launchable")
	}
	if s.assistantNeedsSignIn(context.Background(), projects.AssistantCodex) {
		t.Fatal("cached signed-in codex should be launchable")
	}
	if got := calls(); got != 8 {
		t.Fatalf("codex signed-in cache miss: calls = %d, want 8", got)
	}

	// Removing auth.json (logout) invalidates the cache even with identical binary.
	if err := os.Remove(authFile); err != nil {
		t.Fatal(err)
	}
	if s.assistantNeedsSignIn(context.Background(), projects.AssistantCodex) {
		t.Fatal("re-probed codex should match script")
	}
	if got := calls(); got != 9 {
		t.Fatalf("auth.json removal did not invalidate codex cache: calls = %d, want 9", got)
	}

	// Switching CODEX_HOME invalidates the cache.
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex-b"))
	if s.assistantNeedsSignIn(context.Background(), projects.AssistantCodex) {
		t.Fatal("re-probed codex in new CODEX_HOME should match script")
	}
	if got := calls(); got != 10 {
		t.Fatalf("CODEX_HOME change did not invalidate codex cache: calls = %d, want 10", got)
	}
}
