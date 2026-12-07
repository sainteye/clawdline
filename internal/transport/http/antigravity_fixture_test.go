package http

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/daemon/antigravity"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func mountAntigravityFixture(s *Server) *antigravity.Service {
	if ag, ok := s.antigravityService().(*antigravity.Service); ok {
		return ag
	}
	ag := antigravity.New(s.cfg, s.settingsFile())
	ag.BindRuntime(antigravity.Runtime{
		Store: s.store, RegisteredProject: s.RegisteredProjectPath,
		Memory: s.memoryLaunchText, Title: s.automaticOwnedTitle, GeminiQuota: s.recordNativeGeminiQuota,
		Language: func(assistant string) string {
			if s.broker == nil {
				return ""
			}
			return s.broker.SessionLanguage(assistant)
		},
	})
	WithAntigravityService(ag)(s)
	WithCapacityArea("antigravity", ag.CapacityMeasures)(s)
	return ag
}

func (s *Server) startAntigravityFixture(ctx context.Context) (func(), error) {
	return mountAntigravityFixture(s).StartAntigravitySessions(ctx)
}

func (s *Server) setOwnedFixtureHost(assistant session.Assistant, host *antigravitysession.Host) {
	ag := mountAntigravityFixture(s)
	if !ag.CompareAndSwapOwnedHost(assistant, ag.OwnedHost(assistant), host) {
		panic("owned fixture host changed")
	}
}

func automaticGeminiFixture(t *testing.T) (*Server, session.Session) {
	t.Helper()
	t.Setenv("CLW_HTTP_PEER", "yes")
	s := capacityServer(t)
	s.icons = &icon.Registry{}
	s.broker = newBroker(s)
	s.terminals = []ports.TerminalHost{mountAntigravityFixture(s).Terminal()}
	s.inventory = app.Inventory{Terminals: s.terminals}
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
	stop, err := s.startAntigravityFixture(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	row, err := s.ownedHost(session.AssistantAntigravity).Open(t.Context(), ports.OpenRequest{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	return s, row
}

func sendAutomaticFixture(t *testing.T, s *Server, row session.Session, text string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		h := s.ownedHost(row.Assistant)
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
