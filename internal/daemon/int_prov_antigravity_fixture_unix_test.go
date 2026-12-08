//go:build darwin || linux

package daemon

import ()

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/antigravity"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func intProvAutomaticGeminiFixture(t *testing.T) (*Server, session.Session) {
	t.Helper()
	t.Setenv("CLW_HTTP_PEER", "yes")
	s := intProvNew(t, config.Config{})

	intProvConfigureInventory(s, app.Inventory{Terminals: []ports.TerminalHost{intProvMountAntigravityFixture(s).Terminal()}})
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "antigravity-acp"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "antigravity-acp", "settings.json"), []byte(`{"useG1Credits":false,"auth":{"type":"oauth-personal"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"executable": exe, "accountDir": dir, "args": []string{"-test.run=^TestOwnedHTTPPeer$"}})
	if err := os.WriteFile(filepath.Join(s.cfg.Dir, "antigravity-acp-pilot.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	stop, err := intProvStartAntigravityFixture(s, t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	row, err := ownedHost(s, session.AssistantAntigravity).Open(t.Context(), ports.OpenRequest{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	return s, row
}

func intProvSendAutomaticFixture(t *testing.T, s *Server, row session.Session, text string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		h := ownedHost(s, row.Assistant)
		err := h.Send(t.Context(), row, text)
		if err == nil {
			// A message sent during a turn is queued; wait until it is written.
			for rows, _ := h.QueueUse(); rows > 0; rows, _ = h.QueueUse() {
				if time.Now().After(deadline) {
					t.Fatal("queued message was not sent")
				}
				time.Sleep(time.Millisecond)
			}
			return
		}
		if err.Error() != "antigravity_session_busy" || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
}

func intProvMountAntigravityFixture(s *Server) *antigravity.Service {
	return antigravityService(s).(*antigravity.Service)
}

func intProvStartAntigravityFixture(s *Server, ctx context.Context) (func(), error) {
	return intProvMountAntigravityFixture(s).StartAntigravitySessions(ctx)
}

func intProvSetOwnedFixtureHost(s *Server, assistant session.Assistant, host *antigravitysession.Host) {
	ag := intProvMountAntigravityFixture(s)
	if !ag.CompareAndSwapOwnedHost(assistant, ag.OwnedHost(assistant), host) {
		panic("owned fixture host changed")
	}
}

func intProvPromptSuggestionUsage(s *Server) (int, int) {
	readings := sessionFeaturesHooks(s).CapacityMeasures()
	return int(readings["session.prompt_suggestion_turns"]().Used), int(readings["session.prompt_suggestion_runs"]().Used)
}

func intProvStartCapacity(t *testing.T, s *Server) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	s.StartCapacity(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec := httptest.NewRecorder()
		intProvServe(t, s, rec, httptest.NewRequest(http.MethodGet, "/v1/capacity", nil))
		var panel contract.CapacityPanel
		if rec.Code == 200 && json.Unmarshal(rec.Body.Bytes(), &panel) == nil && panel.Capacity.Beat.Passes > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("capacity sampling did not start")
}

func intProvCapacityEntry(t *testing.T, panel contract.CapacityDiagnostics, name string) contract.CapacityEntry {
	t.Helper()
	for _, entry := range panel.Entries {
		if entry.Name == name {
			return entry
		}
	}
	t.Fatalf("no capacity entry %q", name)
	return contract.CapacityEntry{}
}
