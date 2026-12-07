package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/skillfile"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/skills"
)

func skillTestServer(t *testing.T) (*Server, skillfile.Paths) {
	t.Helper()
	root := t.TempDir()
	p := skillfile.Paths{
		Home:     filepath.Join(root, "home"),
		StateDir: filepath.Join(root, "home", ".config", "clawdline-next"),
		Foreign:  []string{filepath.Join(root, "home", ".config", "clawdline")},
	}
	s := &Server{cfg: config.Config{Dir: p.StateDir}, skillInstaller: testSkillInstallPort(func() skillfile.Paths { return p })}
	return s, p
}

func skillReply(t *testing.T, s *Server, route func(http.ResponseWriter, *http.Request), method, path string) map[string]contract.SkillTarget {
	return skillReplyWithBody(t, s, route, method, path, "")
}

func skillReplyWithBody(t *testing.T, s *Server, route func(http.ResponseWriter, *http.Request), method, path, body string) map[string]contract.SkillTarget {
	t.Helper()
	rec := skillInstallRequest(t, route, method, path, body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body)
	}
	var reply contract.SkillReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	out := map[string]contract.SkillTarget{}
	for _, target := range reply.Targets {
		out[string(target.Assistant)] = target
	}
	return out
}

// A paired browser — the phone over Cloud, or a device on the network — can
// neither read nor install: both files are this machine's person's own
// assistant configuration.
func TestOnlyThisMachineReadsOrInstallsTheSkill(t *testing.T) {
	s, p := skillTestServer(t)
	for _, c := range []struct {
		route  func(http.ResponseWriter, *http.Request)
		method string
		path   string
	}{
		{s.skillRoute, http.MethodGet, "/v1/skill"},
		{s.skillInstallRoute, http.MethodPost, "/v1/skill/install"},
	} {
		if rec := skillInstallRequest(t, c.route, c.method, c.path, "", false); rec.Code != http.StatusForbidden {
			t.Fatalf("paired browser %s %s = %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if _, err := os.Lstat(skillfile.StubPath(p.Home)); !os.IsNotExist(err) {
		t.Fatalf("a refused install wrote: %v", err)
	}
}

// One press installs where nothing was, and leaves somebody's own file alone.
func TestThePressInstallsOnlyWhatIsMissingOrOurs(t *testing.T) {
	s, p := skillTestServer(t)
	theirs := []byte("somebody's own codex skill\n")
	if err := os.MkdirAll(filepath.Dir(skillfile.AgentsStubPath(p.Home)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillfile.AgentsStubPath(p.Home), theirs, 0o644); err != nil {
		t.Fatal(err)
	}

	before := skillReply(t, s, s.skillRoute, http.MethodGet, "/v1/skill")
	if before["claude"].State != "missing" || before["codex"].State != "other" {
		t.Fatalf("before = %+v", before)
	}
	if _, err := os.Lstat(filepath.Dir(skillfile.StubPath(p.Home))); !os.IsNotExist(err) {
		t.Fatalf("reading made the skill directory: %v", err)
	}

	after := skillReply(t, s, s.skillInstallRoute, http.MethodPost, "/v1/skill/install")
	if c := after["claude"]; c.State != "current" || c.Outcome != "installed" {
		t.Fatalf("claude = %+v", c)
	}
	if c := after["codex"]; c.State != "other" || c.Outcome != "skipped" {
		t.Fatalf("codex = %+v", c)
	}
	if got, _ := os.ReadFile(skillfile.StubPath(p.Home)); string(got) != string(skills.Stub()) {
		t.Fatal("the installed stub is not this build's")
	}
	if got, _ := os.ReadFile(skillfile.AgentsStubPath(p.Home)); string(got) != string(theirs) {
		t.Fatalf("somebody's file was replaced: %q", got)
	}

	again := skillReply(t, s, s.skillInstallRoute, http.MethodPost, "/v1/skill/install")
	if c := again["claude"]; c.State != "current" || c.Outcome != "skipped" {
		t.Fatalf("a second press = %+v", c)
	}

	// Editing claude's stub after install leaves it skipped by default, while
	// an explicit replace backs up both claude's edit and codex's other file.
	edited := []byte("locally edited claude skill\n")
	if err := os.WriteFile(skillfile.StubPath(p.Home), edited, 0o644); err != nil {
		t.Fatal(err)
	}
	skipped := skillReply(t, s, s.skillInstallRoute, http.MethodPost, "/v1/skill/install")
	if c := skipped["claude"]; c.State != "changed" || c.Outcome != "skipped" {
		t.Fatalf("default install over edited claude = %+v", c)
	}
	if c := skipped["codex"]; c.State != "other" || c.Outcome != "skipped" {
		t.Fatalf("default install over other codex = %+v", c)
	}

	replaced := skillReplyWithBody(t, s, s.skillInstallRoute, http.MethodPost, "/v1/skill/install", `{"replace":true}`)
	if c := replaced["claude"]; c.State != "current" || c.Outcome != "updated" || c.BackupPath == "" {
		t.Fatalf("replace claude = %+v", c)
	} else if got, _ := os.ReadFile(c.BackupPath); string(got) != string(edited) {
		t.Fatalf("claude backup = %q, want %q", got, edited)
	}
	if c := replaced["codex"]; c.State != "current" || c.Outcome != "installed" || c.BackupPath == "" {
		t.Fatalf("replace codex = %+v", c)
	} else if got, _ := os.ReadFile(c.BackupPath); string(got) != string(theirs) {
		t.Fatalf("codex backup = %q, want %q", got, theirs)
	}
	if rec := skillInstallRequest(t, s.skillInstallRoute, http.MethodPost, "/v1/skill/install", `{"unknown":true}`, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d %s", rec.Code, rec.Body)
	}
}

func skillInstallRequest(t *testing.T, route func(http.ResponseWriter, *http.Request), method, path, body string, local bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), accessKey{}, access{verdict: auth.Verdict{Allowed: true, Local: local}}))
	rec := httptest.NewRecorder()
	route(rec, req)
	return rec
}
