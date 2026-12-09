package projectassistants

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
	s1, err := newTestService(t, cfg)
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
	_ = s1.Store.Close()

	// Exercise optional adapter failures in a standalone service.
	s2, err := newTestService(t, cfg)
	if err != nil {
		t.Fatalf("New(unwired): %v", err)
	}
	s2.projectAssistants.routineWebhook = nil
	s2.projectAssistants.nativeLoginProfiles = false
	s2.projectAssistants.nativeACP = false
	t.Cleanup(func() {
		_ = s2.StopProjectAssistants(context.Background())
		_ = s2.Store.Close()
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

	// 4. Omitting BotACPPort degrades safely and fails closed:
	//    - first-run reports unsupported agents
	//    - bots.server_probe_readers reports Known=false (never invents 0)
	//    - Claude local rules route returns 501 pa_unsupported instead of 200 empty list
	//    - StartRefusalMetrics starts and stops cleanly
	rec = do(http.MethodGet, "/v1/project-assistants/first-run", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unwired first-run: %d %s", rec.Code, rec.Body.String())
	}
	var firstRun contract.ProjectAssistantFirstRun
	if err := json.Unmarshal(rec.Body.Bytes(), &firstRun); err != nil || len(firstRun.Agents) == 0 {
		t.Fatalf("decode unwired first-run: %v %s", err, rec.Body.String())
	}
	for _, agent := range firstRun.Agents {
		if agent.State != contract.ProjectAssistantFirstRunStateUnsupported {
			t.Fatalf("expected unsupported state for %s when BotACPPort is omitted, got %s", agent.Agent, agent.State)
		}
	}
	if reading := s2.botServerProbeReadersMeasure(); reading.Known {
		t.Fatalf("expected bots.server_probe_readers Known=false when BotACPPort is omitted, got %+v", reading)
	}
}

func TestUnwiredBotACPRulesFailsClosedForClaudeAndKeepsCodex(t *testing.T) {
	f := newPAServerFixture(t, true)
	f.s.projectAssistants.nativeACP = false
	f.enable(t)

	codexReq := f.create()
	codexReq.Command.Key.BotID = "bot-codex-unwired"
	codexReq.Command.IdempotencyKey = "create-codex-unwired"
	codexReq.Settings.Agent = contract.ProjectAssistantAgentCodex
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, codexReq))

	claudeReq := f.create()
	claudeReq.Command.Key.BotID = "bot-claude-unwired"
	claudeReq.Command.IdempotencyKey = "create-claude-unwired"
	claudeReq.Settings.Agent = contract.ProjectAssistantAgentClaude
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, claudeReq))

	// Claude Bot must fail closed with 501 pa_unsupported instead of 200 empty rules.
	claudeRules := f.request(t, http.MethodGet, "/v1/project-assistants/bot-claude-unwired/rules?machine_id="+f.key.MachineID, f.local, nil)
	if claudeRules.Code != http.StatusNotImplemented || !strings.Contains(claudeRules.Body.String(), `"pa_unsupported"`) {
		t.Fatalf("expected 501 pa_unsupported for unwired Claude rules, got %d %s", claudeRules.Code, claudeRules.Body.String())
	}
	// Non-Claude Bot keeps its source rules list (HTTP 200).
	codexRules := f.request(t, http.MethodGet, "/v1/project-assistants/bot-codex-unwired/rules?machine_id="+f.key.MachineID, f.local, nil)
	if codexRules.Code != http.StatusOK {
		t.Fatalf("expected 200 for Codex Bot source rules even without BotACPPort, got %d %s", codexRules.Code, codexRules.Body.String())
	}
}
