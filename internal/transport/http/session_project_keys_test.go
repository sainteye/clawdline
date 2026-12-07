package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// projectFixture lays out a repository, a linked worktree of it outside its
// tree, a subdirectory, and an unrelated repository, the way git writes them.
func projectFixture(t *testing.T) (repo, worktree, sub, other string) {
	t.Helper()
	root := t.TempDir()
	repo = filepath.Join(root, "repo")
	worktree = filepath.Join(root, "scratch", "feature")
	sub = filepath.Join(repo, "web", "console")
	other = filepath.Join(root, "other")
	admin := filepath.Join(repo, ".git", "worktrees", "feature")
	for _, dir := range []string{admin, worktree, sub, filepath.Join(other, ".git")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(worktree, ".git"), "gitdir: "+admin+"\n")
	write(filepath.Join(admin, "commondir"), "../..\n")
	return repo, worktree, sub, other
}

// The assignment dialog offers a Session by `project_key`; the claim accepts
// it by sessionInProject. Both must give the same answer for every place a
// Session can be working in, or the dialog offers what the claim refuses.
func TestTheSessionListsProjectKeyIsTheClaimsAnswer(t *testing.T) {
	repo, worktree, sub, other := projectFixture(t)
	want, ok := projects.CanonicalProjectKey(repo)
	if !ok {
		t.Fatal("the repository has no key")
	}
	item := work.ItemV2{ProjectPath: want}
	s := &Server{cfg: config.Config{Dir: t.TempDir()}}
	bindFixtureProjects(s, nil)
	for _, c := range []struct {
		cwd    string
		inside bool
	}{{repo, true}, {worktree, true}, {sub, true}, {other, false}} {
		key, ok := s.cachedProjectKey(c.cwd)
		if !ok {
			t.Fatalf("%s: no key", c.cwd)
		}
		claim := SessionInWorkProject(session.Session{CWD: c.cwd}, item)
		if (key == want) != claim || claim != c.inside {
			t.Errorf("%s: list key %q (project %q), claim accepts %v, want %v", c.cwd, key, want, claim, c.inside)
		}
	}
	if key, ok := s.cachedProjectKey(""); ok || key != "" {
		t.Errorf("an unread cwd has a key: %q", key)
	}
}

// What the console and Cloud read: the full list and the machine list both
// carry the key beside the cwd.
func TestBothSessionListsCarryTheProjectKey(t *testing.T) {
	_, worktree, _, _ := projectFixture(t)
	want, _ := projects.CanonicalProjectKey(worktree)
	item := session.Session{ID: "%7", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		State: session.StateIdle, CWD: worktree, ConversationID: "conversation-7"}
	s := paneServer(t, &pane{s: item})
	s.cfg = config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}
	bindFixtureProjects(s, nil)
	for _, path := range []string{"/v1/sessions", "/v1/sessions?parts=list"} {
		rec := httptest.NewRecorder()
		s.sessions(rec, httptest.NewRequest(http.MethodGet, path, nil))
		var payload struct {
			Sessions []map[string]any `json:"sessions"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || len(payload.Sessions) != 1 {
			t.Fatalf("%s: %v %s", path, err, rec.Body)
		}
		if got := payload.Sessions[0]["project_key"]; got != want || want == worktree {
			t.Errorf("%s: project_key %v, want the repository %q", path, got, want)
		}
	}
}
