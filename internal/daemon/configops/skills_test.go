package configops

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/skillmenu"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type testSkillMenuAdapter struct{ cache *skillmenu.Cache }

func newTestSkillMenu() daemonports.SkillMenuPort {
	return &testSkillMenuAdapter{cache: skillmenu.NewCache()}
}

func toTestSkillReading(r skillmenu.Reading) daemonports.SkillMenuReading {
	skills := make([]daemonports.SkillMenuEntry, 0, len(r.Skills))
	for _, s := range r.Skills {
		skills = append(skills, daemonports.SkillMenuEntry{Name: s.Name, Description: s.Description, Source: string(s.Source), Invocation: s.Invocation})
	}
	return daemonports.SkillMenuReading{Skills: skills, Truncated: r.Truncated}
}

func fromTestSkillReading(r daemonports.SkillMenuReading) skillmenu.Reading {
	skills := make([]skillmenu.Skill, 0, len(r.Skills))
	for _, s := range r.Skills {
		skills = append(skills, skillmenu.Skill{Name: s.Name, Description: s.Description, Source: skillmenu.Source(s.Source), Invocation: s.Invocation})
	}
	return skillmenu.Reading{Skills: skills, Truncated: r.Truncated}
}

func (a *testSkillMenuAdapter) Get(key string, read func() daemonports.SkillMenuReading) (daemonports.SkillMenuReading, time.Time) {
	r, at := a.cache.Get(key, func() skillmenu.Reading { return fromTestSkillReading(read()) })
	return toTestSkillReading(r), at
}
func (a *testSkillMenuAdapter) SetLimit(limit int64)      { a.cache.SetLimit(limit) }
func (a *testSkillMenuAdapter) Reading() capacity.Reading { return a.cache.Reading() }
func (a *testSkillMenuAdapter) Claude(cwd, home string) daemonports.SkillMenuReading {
	return toTestSkillReading(skillmenu.Claude(cwd, home))
}
func (a *testSkillMenuAdapter) Codex(path, home string) daemonports.SkillMenuReading {
	return toTestSkillReading(skillmenu.Codex(path, home))
}
func (a *testSkillMenuAdapter) WithCodexPrompts(r daemonports.SkillMenuReading, home string) daemonports.SkillMenuReading {
	return toTestSkillReading(skillmenu.WithCodexPrompts(fromTestSkillReading(r), home))
}
func (a *testSkillMenuAdapter) Antigravity(cwd, home string) daemonports.SkillMenuReading {
	return toTestSkillReading(skillmenu.Antigravity(cwd, home))
}

// The slash menu is read per session, by the id on its row: Claude's from its
// working directory, Codex's from its own rollout, and a session this daemon
// cannot place is refused rather than answered with an empty menu.
func TestTheSlashMenuIsReadPerSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	work := t.TempDir()
	skillFile := filepath.Join(work, ".claude", "skills", "ship", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillFile, []byte("---\ndescription: Ship it\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commandFile := filepath.Join(work, ".claude", "commands", "inspect.md")
	if err := os.MkdirAll(filepath.Dir(commandFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(commandFile, []byte("---\ndescription: Inspect it\n---\nPRIVATE COMMAND BODY"), 0o644); err != nil {
		t.Fatal(err)
	}
	promptFile := filepath.Join(home, ".codex", "prompts", "audit.md")
	if err := os.MkdirAll(filepath.Dir(promptFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(promptFile, []byte("---\ndescription: Audit it\n---\nPRIVATE PROMPT BODY"), 0o644); err != nil {
		t.Fatal(err)
	}
	geminiWork := t.TempDir()
	geminiSkillFile := filepath.Join(geminiWork, ".gemini", "skills", "audit", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(geminiSkillFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(geminiSkillFile, []byte("---\ndescription: Audit it\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reading := session.Inventory{Provenance: "ps", Complete: true, Sessions: []session.Session{
		{ID: "%81", TTY: "ttys081", Assistant: session.AssistantClaude, CWD: work},
		{ID: "%82", TTY: "ttys082", Assistant: session.AssistantClaude},
		{ID: "%83", TTY: "ttys083", Assistant: session.AssistantCodex},
		{ID: "%84", TTY: "ttys084", Assistant: session.AssistantAntigravity, CWD: geminiWork},
		{ID: "%85", TTY: "ttys085", Assistant: session.AssistantAntigravity},
	}}
	s := New(Options{StateDir: t.TempDir(), SkillMenu: newTestSkillMenu()})
	s.BindRuntime(Runtime{
		AdmitPinnedTarget: func(http.ResponseWriter, *http.Request, string) bool { return true },
		FindSessionForRead: func(_ context.Context, id string) (session.Session, error) {
			for _, row := range reading.Sessions {
				if row.ID == id {
					return row, nil
				}
			}
			return session.Session{}, app.Refusal{Code: "session_not_found", RawDetail: true}
		},
	})
	f := newServiceFixture(t, s, testRoutes{{
		Route:  httptransport.Route{Method: "*", Pattern: "/v1/sessions/"},
		Policy: httptransport.MustPolicyForRoute("/v1/sessions/"),
		Handle: func(w http.ResponseWriter, r *http.Request) {
			path := strings.Split(strings.TrimPrefix(httptransport.RoutePath(r), "/v1/sessions/"), "/")
			if r.Method != http.MethodGet || len(path) != 2 || path[1] != "skills" {
				httptransport.WriteNoSuchRoute(w, r)
				return
			}
			s.SessionSkills(w, r, httptransport.DecodeSegment(path[0]))
		},
	}})
	get := func(target, method string) *httptest.ResponseRecorder {
		return f.call(method, target, "", f.readOnly)
	}

	rec := get("/v1/sessions/%2581/skills", http.MethodGet)
	var reply contract.SkillsReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("a Claude session: %d %s", rec.Code, rec.Body)
	}
	if len(reply.Skills) != 2 || reply.Skills[0].Name != "inspect" || reply.Skills[0].Description != "Inspect it" || reply.Skills[0].Invocation != "/inspect" || reply.Skills[1].Name != "ship" ||
		reply.Skills[0].Source != contract.SkillSourceProject || reply.ObservedAt == 0 {
		t.Fatalf("answer %s", rec.Body)
	}
	// No path or body leaves; commands additionally carry their exact invocation.
	if strings.Contains(rec.Body.String(), work) || strings.Contains(rec.Body.String(), "body") || strings.Contains(rec.Body.String(), "PRIVATE") {
		t.Fatalf("the answer carries more than metadata: %s", rec.Body)
	}
	if r := s.SkillsReading(); !r.Known || r.Used != 1 {
		t.Errorf("the cache row after one read: %+v", r)
	}

	if rec := get("/v1/sessions/%2582/skills", http.MethodGet); rec.Code != http.StatusNotFound ||
		!strings.Contains(rec.Body.String(), `"not_found"`) {
		t.Fatalf("a Claude session with no directory: %d %s", rec.Code, rec.Body)
	}
	if rec := get("/v1/sessions/%2583/skills", http.MethodGet); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"invocation":"/prompts:audit"`) || strings.Contains(rec.Body.String(), "PRIVATE") {
		t.Fatalf("a Codex session started fresh: %d %s", rec.Code, rec.Body)
	}
	recGemini := get("/v1/sessions/%2584/skills", http.MethodGet)
	var geminiReply contract.SkillsReply
	if err := json.Unmarshal(recGemini.Body.Bytes(), &geminiReply); err != nil || recGemini.Code != http.StatusOK {
		t.Fatalf("a Gemini session: %d %s", recGemini.Code, recGemini.Body)
	}
	if len(geminiReply.Skills) != 1 || geminiReply.Skills[0].Name != "audit" || geminiReply.Skills[0].Description != "Audit it" {
		t.Fatalf("gemini answer: %s", recGemini.Body)
	}
	if rec := get("/v1/sessions/%2585/skills", http.MethodGet); rec.Code != http.StatusNotFound ||
		!strings.Contains(rec.Body.String(), `"not_found"`) {
		t.Fatalf("a Gemini session with no directory: %d %s", rec.Code, rec.Body)
	}
	if rec := get("/v1/sessions/%2599/skills", http.MethodGet); rec.Code != http.StatusNotFound {
		t.Fatalf("a session a complete reading does not hold: %d %s", rec.Code, rec.Body)
	}
	if rec := f.call(http.MethodPost, "/v1/sessions/%2581/skills", "", f.sender); rec.Code != http.StatusNotImplemented {
		t.Fatalf("a POST was taken as the read: %d", rec.Code)
	}

	// A server with no cache still answers, and its row is a known zero.
	bare := New(Options{StateDir: t.TempDir()})
	if r := bare.SkillsReading(); !r.Known || r.Used != 0 {
		t.Errorf("no cache: %+v", r)
	}
	if capacity.Default(capacity.CacheSessionSkills) <= 0 {
		t.Error("the skills cache has no registered limit")
	}
}
