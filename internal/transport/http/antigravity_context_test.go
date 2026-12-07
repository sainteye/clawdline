//go:build darwin || linux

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
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestGeminiRoleStartBindsTheExistingActorAndKeepsOriginalResumeRole(t *testing.T) {
	s := capacityServer(t)
	bindFixtureProjects(s, &icon.Registry{})
	host := mountAntigravityFixture(s).Terminal()
	s.terminals = []ports.TerminalHost{host}
	s.inventory = app.Inventory{Terminals: s.terminals}
	s.broker = newBroker(s)
	profile := t.TempDir()
	for _, dir := range []string{"antigravity-acp", ".git"} {
		if err := os.MkdirAll(filepath.Join(profile, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(profile, "antigravity-acp", "settings.json"), []byte(`{"auth":{"type":"oauth-personal"},"useG1Credits":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLW_HTTP_PEER", "yes")
	cfg, _ := json.Marshal(map[string]any{"executable": exe, "accountDir": profile, "args": []string{"-test.run=^TestOwnedHTTPPeer$"}})
	if err := os.WriteFile(filepath.Join(s.cfg.Dir, "antigravity-acp-pilot.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(t.TempDir(), "places.json")
	paths, _ := json.Marshal([]string{profile})
	if err := os.WriteFile(fixture, paths, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(projects.FixtureEnv, fixture)
	places := s.listProjectPlaces(nil, 40)
	if len(places) != 1 {
		t.Fatal("isolated Project missing")
	}
	stop, err := s.startAntigravityFixture(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { stop() }()
	rec := httptest.NewRecorder()
	s.startPlace(rec, httptest.NewRequest(http.MethodPost, "/v1/places/fixture/start/antigravity/as/backend", nil), places[0].ID, "antigravity", "", "backend")
	var started contract.PlaceStarted
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &started) != nil || started.Persona != "backend" {
		t.Fatalf("start=%d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(profile, "last-prompt.json")); !os.IsNotExist(err) {
		t.Fatal("opening sent a model input")
	}
	inv, err := s.ownedHost(session.AssistantAntigravity).Inventory(context.Background())
	if err != nil || len(inv.Sessions) != 1 {
		t.Fatal("missing owned conversation", err)
	}
	row := inv.Sessions[0]
	binding, found, err := s.store.SquadBindingForSession(context.Background(), row.ID, row.ConversationID)
	if err != nil || !found || binding.DefinitionID != "clawdline.persona.backend" {
		t.Fatal("role actor not bound to owned and native identities", err)
	}
	if err := s.ownedHost(session.AssistantAntigravity).Send(context.Background(), row, "original user input"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	// The peer writes the prompt before the capability path. Its completed
	// response, observed as idle, establishes that both files have been closed.
	for {
		inv, err := s.ownedHost(session.AssistantAntigravity).Inventory(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(inv.Sessions) == 1 && inv.Sessions[0].State == session.StateIdle {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("native prompt did not complete")
		}
		time.Sleep(time.Millisecond)
	}
	data, err := os.ReadFile(filepath.Join(profile, "last-prompt.json"))
	if err != nil {
		t.Fatal(err)
	}
	var prompt []struct {
		Text     string
		Resource struct{ Text string }
	}
	// AGY 1.5 keeps only a link to an embedded resource, so the role travels
	// in the prompt's own text, before the person's unchanged input.
	if json.Unmarshal(data, &prompt) != nil || len(prompt) != 1 || !strings.HasPrefix(prompt[0].Text, "<clawdline_instructions>\n") || !strings.Contains(prompt[0].Text, "golang-concurrency") || !strings.HasSuffix(prompt[0].Text, "\n</clawdline_instructions>\n\noriginal user input") {
		t.Fatalf("role/skill or original input missing: %s", data)
	}
	data, err = os.ReadFile(filepath.Join(profile, "last-capability-path"))
	if err != nil || len(data) == 0 {
		t.Fatal("native tool environment lacks its role actor", err)
	}
	capability, err := os.ReadFile(string(data))
	if err != nil {
		t.Fatal(err)
	}
	actor, bound, err := s.store.AuthenticateSquadActor(context.Background(), strings.TrimSpace(string(capability)))
	if err != nil || !bound || actor.TerminalID != row.ID || actor.ConversationID != row.ConversationID {
		t.Fatal("wrong capability owner", err)
	}
	stop()
	stop, err = s.startAntigravityFixture(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wrong := httptest.NewRecorder()
	s.resumeOwnedAssistant(wrong, httptest.NewRequest(http.MethodPost, "/resume", nil), places[0].ID, row.ConversationID, "architect", projects.AssistantAntigravity)
	if wrong.Code != http.StatusConflict || !strings.Contains(wrong.Body.String(), "snapshot_persona_conflict") {
		t.Fatal("resume changed the original role", wrong.Code, wrong.Body.String())
	}
	resumed := httptest.NewRecorder()
	s.resumeOwnedAssistant(resumed, httptest.NewRequest(http.MethodPost, "/resume", nil), places[0].ID, row.ConversationID, "backend", projects.AssistantAntigravity)
	var result contract.PlaceResumed
	if resumed.Code != 200 || json.Unmarshal(resumed.Body.Bytes(), &result) != nil || result.ID != row.ID || result.Persona != "backend" {
		t.Fatal("original role did not resume", resumed.Code, resumed.Body.String())
	}
}
