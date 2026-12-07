package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/config"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type MountBrowser func(*Server, config.Config)

type botAgentFixture struct {
	orchestrator.BotCaller
	Outputs app.OutputTools
}

type botRuntimeFixture struct {
	ProjectAssistantRuntime
	agents      func(string) (botAgentFixture, bool)
	identity    adaptercloud.Identity
	dispatchBot pa.Bot
	observer    func(func(string, string, string, string)) func()
}

func fixtureBots(s *Server) *botRuntimeFixture {
	if bots, ok := s.projectAssistantRuntime().(*botRuntimeFixture); ok {
		return bots
	}
	bots := &botRuntimeFixture{}
	WithProjectAssistantRuntime(bots)(s)
	return bots
}

func (b *botRuntimeFixture) Identity() (adaptercloud.Identity, error) { return b.identity, nil }

func (b *botRuntimeFixture) BrokerBotAgent(_ context.Context, conversation string) (orchestrator.BotCaller, bool) {
	if b.agents != nil {
		bot, ok := b.agents(conversation)
		return bot.BotCaller, ok
	}
	return orchestrator.BotCaller{}, false
}

func (b *botRuntimeFixture) BotImageOutputs(conversation string) (app.OutputTools, bool) {
	if b.agents != nil {
		bot, ok := b.agents(conversation)
		return bot.Outputs, ok
	}
	return nil, false
}

type botCoreFixture struct {
	s                   *Server
	h                   http.Handler
	local, machine, lan string
	key                 pa.BotKey
}

func newBotCoreFixture(t *testing.T) *botCoreFixture {
	t.Helper()
	s, err := newOrchestratorTestServer(config.Config{Dir: t.TempDir(), Port: 7757})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.CloseTaskResources(); _ = s.store.Close() })
	local, machine, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	_, lan, err := s.gate().auth.AddDeviceWithPermission("sender", false)
	if err != nil {
		t.Fatal(err)
	}
	return &botCoreFixture{s: s, h: s.Handler(), local: local, machine: machine, lan: lan,
		key: pa.BotKey{MachineID: "synthetic-bot-machine", BotID: "synthetic-bot"}}
}

func (f *botCoreFixture) request(t *testing.T, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw string
	if body != nil {
		if data, ok := body.(string); ok {
			raw = data
		} else {
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			raw = string(data)
		}
	}
	r := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+token)
	if raw != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func paServerOK(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", w.Code, w.Body)
	}
}

func (b *botRuntimeFixture) LookupDispatchBot(_ context.Context, key pa.BotKey) (pa.Bot, error) {
	if b.dispatchBot.Key == key {
		return b.dispatchBot, nil
	}
	return pa.Bot{}, nil
}

func (b *botRuntimeFixture) RegisterToolRefusalObserver(record func(string, string, string, string)) func() {
	if b.observer != nil {
		return b.observer(record)
	}
	return func() {}
}
