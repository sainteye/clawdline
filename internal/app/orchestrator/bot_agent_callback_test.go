//go:build darwin || linux

package orchestrator

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// `clawdline callback` from a Bot's agent answered root_unresolved: its
// notice is typed into a terminal the agent does not have. The callback now
// belongs to the Bot and its end wakes the Bot's chat.
func TestABotAgentCallbackWakesTheBot(t *testing.T) {
	b, ctx, current, _, completed := botAgentFixture(t)
	current.CallbackAllowed = true
	current.CallbackPersonChain = true
	id := "c0000000-0000-4000-8000-0000000000b1"
	req := callbackRequest(t, id, "sh", "-c", "while [ ! -f release ]; do sleep 0.05; done")
	req.Dir = current.Project.Directory
	req.Root = RootRef{SessionID: botConversation, Assistant: "codex"}
	out, err := b.StartCallback(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	o := out.Record.AssistantOwner
	if o == nil || o.Fence != current.Fence || o.TurnID != current.ActiveTurnID || !o.ContinueOnCompletion ||
		out.Record.Root != nil || out.Record.RootTerminalID != "" {
		t.Fatalf("not the Bot's callback: %+v owner %+v", out.Record, o)
	}
	current.ActiveTurnID = ""
	if err := os.WriteFile(filepath.Join(req.Dir, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	r := settledWithin(t, b, ctx, id, 10*time.Second)
	if r.State != StateSuccess || r.Notice != nil {
		t.Fatalf("settled %s with notice %+v", r.State, r.Notice)
	}
	if len(*completed) != 1 || (*completed)[0].Link.TaskID != id || (*completed)[0].Link.Title != req.Title {
		t.Fatalf("the Bot was not woken: %+v", *completed)
	}
}

func TestABotAgentWhoseTurnEndedOrAnUnknownConversationCannotStartACallback(t *testing.T) {
	b, ctx, current, _, _ := botAgentFixture(t)
	current.CallbackAllowed = true
	current.CallbackPersonChain = true
	req := callbackRequest(t, "c0000000-0000-4000-8000-0000000000b2", "true")
	req.Dir = current.Project.Directory
	req.Root = RootRef{SessionID: "20000000-0000-4000-8000-000000000099", Assistant: "codex"}
	if _, err := b.StartCallback(ctx, req); refusalCode(err) != "root_unresolved" {
		t.Fatalf("unknown conversation answered %v", err)
	}
	current.ActiveTurnID = ""
	req.Root.SessionID = botConversation
	if _, err := b.StartCallback(ctx, req); refusalCode(err) != "bot_turn_ended" {
		t.Fatalf("ended turn answered %v", err)
	}
	rows, _, _ := b.Records(ctx)
	if len(rows) != 0 {
		t.Fatalf("a refusal made %d task(s)", len(rows))
	}
}

func TestBotCallbackAuthorizationMatrix(t *testing.T) {
	b, ctx, current, _, _ := botAgentFixture(t)
	scope, ok := projects.ResolveScope(current.Project.Directory)
	if !ok || scope.Kind != projects.ScopeRepository {
		t.Fatalf("fixture project %q did not resolve to repository scope", current.Project.Directory)
	}
	current.Fence.Project.CanonicalID = scope.Key
	current.Project.Scope.CanonicalID = scope.Key
	current.Fence.Project.Kind = pa.RepositoryProject
	current.Project.Scope.Kind = pa.RepositoryProject

	subDir := filepath.Join(current.Project.Directory, "nested")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	otherDir := t.TempDir()
	escapeLink := filepath.Join(current.Project.Directory, "escape-link")
	if err := os.Symlink(otherDir, escapeLink); err != nil {
		t.Fatal(err)
	}
	worktreeDir := filepath.Join(t.TempDir(), "wt")
	cmd := exec.Command("git", "-C", current.Project.Directory, "worktree", "add", "--detach", worktreeDir, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v (%s)", err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", current.Project.Directory, "worktree", "remove", "--force", worktreeDir).Run()
	})

	refusalCases := []struct {
		name          string
		personChain   bool
		originRefusal string
		allowed       bool
		grantRefusal  string
		dir           string
		wantCode      string
	}{
		{"peer Bot request", false, "callback_peer_request", true, "", current.Project.Directory, "bot_callback_peer_request_refused"},
		{"routine without grant", false, "callback_routine", true, "", current.Project.Directory, "bot_callback_routine_refused"},
		{"restart recovery", false, "callback_restart_recovery", true, "", current.Project.Directory, "bot_callback_restart_recovery_refused"},
		{"non-person origin", false, "callback_origin", true, "", current.Project.Directory, "bot_callback_origin_refused"},
		{"read-only mode", true, "", false, "callback_read_only", current.Project.Directory, "bot_callback_not_granted"},
		{"policy denied", true, "", false, "callback_policy", current.Project.Directory, "bot_callback_not_granted"},
		{"other project directory", true, "", true, "", otherDir, "bot_callback_cross_project_refused"},
		{"symlink escaping project", true, "", true, "", escapeLink, "bot_callback_cross_project_refused"},
	}
	for _, tc := range refusalCases {
		t.Run(tc.name, func(t *testing.T) {
			current.CallbackPersonChain = tc.personChain
			current.CallbackOriginRefusal = tc.originRefusal
			current.CallbackAllowed = tc.allowed
			current.CallbackGrantRefusal = tc.grantRefusal
			req := callbackRequest(t, NewUUID(), "true")
			req.Dir = tc.dir
			req.Root = RootRef{SessionID: botConversation, Assistant: "codex"}
			if _, err := b.StartCallback(ctx, req); refusalCode(err) != tc.wantCode {
				t.Fatalf("got %v, want %s", err, tc.wantCode)
			}
		})
	}
	if rows, _, _ := b.Records(ctx); len(rows) != 0 {
		t.Fatalf("refusals created %d callback task(s)", len(rows))
	}

	current.CallbackPersonChain = true
	current.CallbackOriginRefusal = ""
	current.CallbackAllowed = true
	current.CallbackGrantRefusal = ""
	for _, dir := range []string{subDir, worktreeDir} {
		id := NewUUID()
		req := callbackRequest(t, id, "true")
		req.Dir = dir
		req.Root = RootRef{SessionID: botConversation, Assistant: "codex"}
		if _, err := b.StartCallback(ctx, req); err != nil {
			t.Fatalf("allowed dir %q refused: %v", dir, err)
		}
		if r := settledWithin(t, b, ctx, id, 10*time.Second); r.State != StateSuccess {
			t.Fatalf("allowed dir %q settled as %s: %s", dir, r.State, r.Verdict)
		}
	}
}
