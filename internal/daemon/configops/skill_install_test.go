package configops

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/skillfile"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/skills"
)

func skillTestServer(t *testing.T) (*fixture, skillfile.Paths) {
	t.Helper()
	root := t.TempDir()
	p := skillfile.Paths{
		Home:     filepath.Join(root, "home"),
		StateDir: filepath.Join(root, "home", ".config", "clawdline-next"),
		Foreign:  []string{filepath.Join(root, "home", ".config", "clawdline")},
	}
	s := New(Options{StateDir: p.StateDir, SkillInstaller: &testSkillInstallAdapter{paths: p}})
	return newServiceFixture(t, s), p
}

func skillReply(t *testing.T, f *fixture, method, path string) map[string]contract.SkillTarget {
	return skillReplyWithBody(t, f, method, path, "")
}

func skillReplyWithBody(t *testing.T, f *fixture, method, path, body string) map[string]contract.SkillTarget {
	t.Helper()
	rec := f.call(method, path, body, f.local)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body)
	}
	var reply contract.SkillReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	out := make(map[string]contract.SkillTarget, len(reply.Targets))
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
		method string
		path   string
	}{
		{http.MethodGet, "/v1/skill"},
		{http.MethodPost, "/v1/skill/install"},
	} {
		if rec := s.call(c.method, c.path, "", s.readOnly); rec.Code != http.StatusForbidden {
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

	before := skillReply(t, s, http.MethodGet, "/v1/skill")
	if before["claude"].State != "missing" || before["codex"].State != "other" {
		t.Fatalf("before = %+v", before)
	}
	if _, err := os.Lstat(filepath.Dir(skillfile.StubPath(p.Home))); !os.IsNotExist(err) {
		t.Fatalf("reading made the skill directory: %v", err)
	}

	after := skillReply(t, s, http.MethodPost, "/v1/skill/install")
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

	again := skillReply(t, s, http.MethodPost, "/v1/skill/install")
	if c := again["claude"]; c.State != "current" || c.Outcome != "skipped" {
		t.Fatalf("a second press = %+v", c)
	}

	// Editing claude's stub after install leaves it skipped by default, while
	// an explicit replace backs up both claude's edit and codex's other file.
	edited := []byte("locally edited claude skill\n")
	if err := os.WriteFile(skillfile.StubPath(p.Home), edited, 0o644); err != nil {
		t.Fatal(err)
	}
	skipped := skillReply(t, s, http.MethodPost, "/v1/skill/install")
	if c := skipped["claude"]; c.State != "changed" || c.Outcome != "skipped" {
		t.Fatalf("default install over edited claude = %+v", c)
	}
	if c := skipped["codex"]; c.State != "other" || c.Outcome != "skipped" {
		t.Fatalf("default install over other codex = %+v", c)
	}

	replaced := skillReplyWithBody(t, s, http.MethodPost, "/v1/skill/install", `{"replace":true}`)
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
	if rec := s.call(http.MethodPost, "/v1/skill/install", `{"unknown":true}`, s.local); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d %s", rec.Code, rec.Body)
	}
}

type testSkillInstallAdapter struct{ paths skillfile.Paths }

func (a *testSkillInstallAdapter) ReadTargets(stub []byte) ([]contract.SkillTarget, error) {
	targets := skillfile.Targets(a.paths)
	out := make([]contract.SkillTarget, 0, len(targets))
	for _, p := range targets {
		out = append(out, testReadSkillTarget(p, stub))
	}
	return out, nil
}

func (a *testSkillInstallAdapter) InstallTargets(stub []byte, now time.Time, replace bool) ([]contract.SkillTarget, error) {
	targets := skillfile.Targets(a.paths)
	out := make([]contract.SkillTarget, 0, len(targets))
	for _, p := range targets {
		before := testReadSkillTarget(p, stub)
		outcome := "skipped"
		backupPath := ""
		shouldInstall := before.State == string(skillfile.StateMissing) || before.State == string(skillfile.StateStale)
		if replace && (before.State == string(skillfile.StateChanged) || before.State == string(skillfile.StateOther)) {
			shouldInstall = true
		}
		if shouldInstall {
			var (
				done skillfile.Installation
				err  error
			)
			if replace {
				done, err = skillfile.InstallReplace(p, stub, now)
			} else {
				done, err = skillfile.Install(p, stub, now)
			}
			switch {
			case err == nil:
				outcome = string(done.Outcome)
				backupPath = done.BackupPath
			case errors.Is(err, skillfile.ErrChanged):
				outcome = "skipped"
			default:
				outcome = "failed"
			}
		}
		after := testReadSkillTarget(p, stub)
		after.Outcome = outcome
		after.BackupPath = backupPath
		out = append(out, after)
	}
	return out, nil
}

func testReadSkillTarget(p skillfile.Paths, stub []byte) contract.SkillTarget {
	assistant, path := "claude", skillfile.StubPath(p.Home)
	if p.Target == skillfile.TargetAgents {
		assistant, path = "codex", skillfile.AgentsStubPath(p.Home)
	}
	out := contract.SkillTarget{Assistant: assistant, Path: path, State: "unreadable"}
	if state, err := skillfile.Status(p, stub); err == nil {
		out.State = string(state)
	}
	return out
}
