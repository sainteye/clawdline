package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
)

func TestProjectAssistantOmittedPortsStayVisibleAndSafe(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAWDLINE_ISOLATED", "1")

	cfg := config.Config{Dir: t.TempDir(), Host: "127.0.0.1", Port: 0}
	// Boot once with production adapters and enable Project Assistants so schema is installed.
	s1, err := New(cfg, testProjectAssistantOptions()...)
	if err != nil {
		t.Fatalf("New(wired): %v", err)
	}
	token, _, err := s1.CloudCredentials()
	if err != nil {
		t.Fatalf("CloudCredentials: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/settings/project-assistants", strings.NewReader(`{"enabled":true}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s1.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable project assistants: %d %s", rec.Code, rec.Body.String())
	}
	_ = s1.StopProjectAssistants(context.Background())
	_ = s1.CloseTaskResources()

	// Restart WITHOUT optional project-assistant ports.
	s2, err := New(cfg)
	if err != nil {
		t.Fatalf("New(unwired): %v", err)
	}
	t.Cleanup(func() {
		_ = s2.StopProjectAssistants(context.Background())
		_ = s2.CloseTaskResources()
	})
	do := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		s2.Handler().ServeHTTP(w, r)
		return w
	}

	// 1. Omitting BotLoginProfilesFactory must NOT break Bot host initialization or status/roster reads.
	rec = do(http.MethodGet, "/v1/project-assistants/status", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("omitting login profiles factory broke Bot host status: %d %s", rec.Code, rec.Body.String())
	}
	var statusResp struct {
		Sources []contract.ProjectAssistantSourceStatus `json:"sources"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &statusResp); err != nil || len(statusResp.Sources) == 0 || statusResp.Sources[0].MachineID == "" {
		t.Fatalf("decode status: %v %s", err, rec.Body.String())
	}
	machineID := statusResp.Sources[0].MachineID

	rec = do(http.MethodGet, "/v1/project-assistants?machine_id="+machineID+"&query=&cursor=&page_size=20", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("omitting login profiles factory broke roster read: %d %s", rec.Code, rec.Body.String())
	}
	var roster contract.ProjectAssistantListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &roster); err != nil {
		t.Fatalf("decode roster: %v", err)
	}
	if len(roster.Items) == 0 {
		t.Fatalf("expected Lead Bot in roster, got %+v", roster)
	}
	botID := roster.Items[0].Bot.Key.BotID
	convID := roster.Items[0].Bot.ConversationID

	// 2. Login-profile route reports pa_unsupported (not 403 pa_disabled).
	rec = do(http.MethodGet, "/v1/project-assistants/"+botID+"/login-profiles?machine_id="+machineID+"&conversation_id="+convID+"&agent=codex", "")
	if rec.Code != http.StatusNotImplemented || !strings.Contains(rec.Body.String(), `"pa_unsupported"`) {
		t.Fatalf("expected 501 pa_unsupported on unwired login-profiles, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. Omitting RoutineWebhookPort returns 500 webhook_unavailable on delivery (not 403 webhook_disabled).
	rec = do(http.MethodPost, "/hooks/routines/routine-test-id", `{}`)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `"webhook_unavailable"`) {
		t.Fatalf("expected 500 webhook_unavailable on unwired webhook delivery, got %d %s", rec.Code, rec.Body.String())
	}
}
