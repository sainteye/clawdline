package daemon

import ()

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/sessions"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestAntigravityFoundationRoutesNeverFallThroughToOtherProviders(t *testing.T) {
	s := intOrchServer(t)
	s.ext.antigravity = nil
	s.sessionService().(*sessions.Service).BindRuntime(SessionRuntimeFor(s))
	local, _ := intOrchTokens(t, s)
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/v1/places/place/start/antigravity"},
		{http.MethodPost, "/v1/places/" + projects.MachinePlaceID + "/start/antigravity"},
		{http.MethodPost, "/v1/places/place/resume/antigravity/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"},
		{http.MethodGet, "/v1/places/place/sessions/antigravity"},
	} {
		rec := intOrchServe(s.Handler(), intOrchRequest(tc.method, tc.path, "", local, "", tc.path))
		var got contract.PlaceRefusal
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusConflict ||
			got.Error.Code != "provider_integration_unavailable" || got.Error.DetailKey != "http.1db27562f4ac9522" {
			t.Errorf("%s %s: %d %s (%v)", tc.method, tc.path, rec.Code, rec.Body, err)
		}
	}
}

func TestTheDefaultModelsPickerListsTheCatalogsModels(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Setenv("PATH", t.TempDir())
	dir := filepath.Join(home, ".codex")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"model-sol","display_name":"Sol"},{"slug":"model-astra","display_name":"Astra"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := intOrchServer(t)
	local, _ := intOrchTokens(t, s)
	h := s.Handler()
	rec := intOrchServe(h, intOrchRequest(http.MethodGet, "/v1/settings/default-models", "", local, "", ""))
	var picker struct {
		Models map[string][]struct{ Value, Label string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &picker); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("default model picker HTTP %d: %s (%v)", rec.Code, rec.Body, err)
	}
	wantCodex := make([]string, 0, len(mc.RouterModels)+2)
	for _, rm := range mc.RouterModels {
		wantCodex = append(wantCodex, rm.Slug)
	}
	wantCodex = append(wantCodex, "model-sol", "model-astra")
	if got := picker.Models["codex"]; len(got) != len(wantCodex) {
		t.Fatalf("Codex picker: %+v, want %v", got, wantCodex)
	} else {
		for i, slug := range wantCodex {
			if got[i].Value != slug {
				t.Fatalf("Codex picker[%d] = %+v, want %q (all=%+v)", i, got[i], slug, got)
			}
		}
	}
	raw := intOrchServe(h, intOrchRequest(http.MethodGet, "/v1/model-catalog?agent=claude", "", local, "", ""))
	var catalog contract.ModelCatalogAnswer
	if err := json.Unmarshal(raw.Body.Bytes(), &catalog); err != nil || raw.Code != http.StatusOK || len(catalog.Agents) != 1 {
		t.Fatalf("Claude catalog HTTP %d: %s (%v)", raw.Code, raw.Body, err)
	}
	got, want := picker.Models["claude"], catalog.Agents[0].Models
	if len(got) == 0 || len(got) != len(want) {
		t.Fatalf("Claude picker = %+v, catalog = %+v", got, want)
	}
	for i := range got {
		if got[i].Value != want[i].Value || got[i].Label != want[i].Name {
			t.Errorf("Claude picker row = %+v, catalog row = %+v", got[i], want[i])
		}
	}
}

func TestBotPushKeepsTheAgentSwitchAndLedger(t *testing.T) {
	s := intOrchServer(t)
	var deliveries int
	s.ext.configOps.PushSend = func(ctx context.Context, _, _, terminal, _, _ string) (adapterpush.Delivery, error) {
		deliveries++
		if bot, conversation := adapterpush.BotDestinationFromContext(ctx); bot != "scout" || conversation != "current" || terminal != "" {
			t.Errorf("push target = Bot %q, conversation %q, terminal %q", bot, conversation, terminal)
		}
		return adapterpush.Delivery{Sent: 1}, nil
	}
	send := func() error {
		_, err := s.broker.MachineNotifyBot(t.Context(), "Bot notice", "Synthetic site", "scout", "current")
		return err
	}
	if err := send(); err != nil {
		t.Fatal(err)
	}
	_, hour, err := Store(s).Tasks.Broker.NotificationCounts(t.Context(), "")
	if err != nil || hour != 1 {
		t.Fatalf("notification ledger = %d (%v)", hour, err)
	}
	if _, err := nextconfig.Open(s.cfg.Dir).Set(map[string]any{"orchestrator_agent_notify": false}); err != nil {
		t.Fatal(err)
	}
	if err := send(); err == nil || !strings.Contains(err.Error(), "turned off") || deliveries != 1 {
		t.Fatalf("disabled notifications: deliveries=%d err=%v", deliveries, err)
	}
}

type intOrchCloudLine struct{ machine string }

func (l intOrchCloudLine) Status() cloudtransport.Status {
	return cloudtransport.Status{MachineID: l.machine}
}

func TestBotPushDestinationUsesBotSourceIdentity(t *testing.T) {
	s := intOrchServer(t)
	const local = "bot-local-0123456789abcdef0123456789abcdef"
	if _, err := nextconfig.Open(s.cfg.Dir).Set(map[string]any{"project_assistant_local_machine": local}); err != nil {
		t.Fatal(err)
	}
	httptransport.SetCloudLine(s.cfg.Dir, intOrchCloudLine{machine: "cloud-machine-other"})
	t.Cleanup(func() { httptransport.SetCloudLine(s.cfg.Dir, nil) })
	if got := ExecutionMachine(s); got != "cloud-machine-other" {
		t.Fatalf("live execution machine = %q", got)
	}
	if got := BotPushMachine(s); got != local {
		t.Fatalf("Bot push machine = %q, want saved Bot source %q", got, local)
	}
}
