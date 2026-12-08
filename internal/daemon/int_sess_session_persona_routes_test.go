package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// `…/as/<persona>` is read off a start or a resume before anything opens: a
// name the catalog does not have is refused by code, and `as` where a model
// goes is still only a model that does not exist.
func TestIntSessAStartOrResumePathMayEndWithAPersona(t *testing.T) {
	s := intSessNew(t)
	post := func(path string) (int, map[string]any) {
		w := httptest.NewRecorder()
		s.intSessReadRoute(w, httptest.NewRequest(http.MethodPost, path, nil))
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, body
	}
	code := func(body map[string]any) any {
		if e, ok := body["error"].(map[string]any); ok {
			return e["code"]
		}
		return body["code"]
	}
	for _, path := range []string{
		"/v1/places/p1/start/claude/as/wizard",
		"/v1/places/p1/start/codex/gpt-5/as/Architect",
		"/v1/places/p1/resume/claude/0f1e2d3c-0000-4000-8000-000000000001/as/wizard",
	} {
		if status, body := post(path); status != http.StatusBadRequest || code(body) != "unknown_persona" {
			t.Errorf("%s: %d %v", path, status, body)
		}
	}
	for _, path := range []string{
		"/v1/places/p1/start/claude/as",
		// A resume names its assistant before a persona can follow it.
		"/v1/places/p1/resume/0f1e2d3c-0000-4000-8000-000000000001/as/architect",
		"/v1/places/p1/start/claude/opus/extra/as/architect",
	} {
		if status, _ := post(path); status != http.StatusNotFound && status != http.StatusNotImplemented {
			t.Errorf("%s: %d, want 404 or 501", path, status)
		}
	}
	// A known one is taken off the path and the request goes on to the
	// writing gate, which this bare server has nobody past.
	for _, path := range []string{
		"/v1/places/p1/start/claude/as/architect",
		"/v1/places/p1/start/claude/opus/as/security",
		"/v1/places/p1/resume/codex/0f1e2d3c-0000-4000-8000-000000000001/as/backend",
	} {
		if status, body := post(path); status == http.StatusNotFound || code(body) == "unknown_persona" {
			t.Errorf("%s: %d %v", path, status, body)
		}
	}
}

func TestIntSessASessionRowSaysWhichPersonaItWasLaunchedAs(t *testing.T) {
	s := intSessNew(t)
	item := session.Session{ID: "%4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		Persona: "reality-checker"}
	if got := intSessWire(t, intSessRow(t, s, item).SessionRow)["persona"]; got != "reality-checker" {
		t.Fatalf("persona = %v", got)
	}
	item.Persona = ""
	if _, ok := intSessWire(t, intSessRow(t, s, item).SessionRow)["persona"]; ok {
		t.Fatal("a row launched as nobody names a persona")
	}
}

// A dispatched task's row names the persona its brief asked for.
func TestIntSessATaskRowNamesItsPersona(t *testing.T) {
	s := intSessNew(t)
	row := intSessTaskRow(context.Background(), s, orchestrator.Record{ID: "t", Assistant: "codex", RecordLaunchOptions: brokerstate.RecordLaunchOptions{Persona: "security"}})
	if got := intSessWire(t, row)["persona"]; got != "security" {
		t.Fatalf("persona = %v", got)
	}
	row = intSessTaskRow(context.Background(), s, orchestrator.Record{ID: "t", Assistant: "codex"})
	if _, ok := intSessWire(t, row)["persona"]; ok {
		t.Fatal("a task with no persona names one")
	}
}

// The Start sheet offers the same model catalog as Settings and the Board, so
// the start route admits every name the launch policy admits, for every
// assistant. `as` stays reserved for the persona suffix.
func TestIntSessAStartPathAdmitsTheCatalogsModelNames(t *testing.T) {
	s := intSessNew(t)
	post := func(path string) int {
		w := httptest.NewRecorder()
		s.intSessReadRoute(w, httptest.NewRequest(http.MethodPost, path, nil))
		return w.Code
	}
	for _, path := range []string{
		"/v1/places/p1/start/claude/fable",
		"/v1/places/p1/start/claude/opus",
		"/v1/places/p1/start/codex/gpt-5.5",
		"/v1/places/p1/start/codex/gpt-5.5-codex/as/architect",
	} {
		if status := post(path); status == http.StatusNotFound {
			t.Errorf("%s: refused as an unknown model", path)
		}
	}
	for _, path := range []string{
		"/v1/places/p1/start/claude/as",
		"/v1/places/p1/start/claude/Opus",
		"/v1/places/p1/start/codex/-gpt",
		"/v1/places/p1/start/codex/gpt%205",
	} {
		if status := post(path); status != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, status)
		}
	}
}
