package daemon_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/adapters/jiraissues"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantwebhook"
	"github.com/sainteye/clawdline/internal/adapters/updatecheck"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestDaemonNewWiresAllProductionPorts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", t.TempDir())

	dir := filepath.Join(home, "state")
	cfg := config.Config{Dir: dir, Host: "127.0.0.1", Port: 7799}

	// Pre-populate a valid synthetic Jira credential so the Jira wiring test
	// distinguishes a wired JiraAdapter ("connected") from an unwired nil port.
	jiraStore := jiraissues.Store{Dir: filepath.Join(dir, "integrations", "jira")}
	if err := jiraStore.Save(jiraissues.Credential{
		Site:    "https://example.atlassian.net",
		Email:   "dev@example.com",
		Token:   "secret-token",
		Account: "Dev User",
	}); err != nil {
		t.Fatalf("save jira cred: %v", err)
	}

	srv, err := daemon.New(cfg)
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.StopProjectAssistants(context.Background())
		_ = srv.StopCodeGraph(context.Background())
		_ = srv.CloseTaskResources()
		_ = srv.CloseComputer()
		srv.StopGitHub()
	})
	if projectassistantwebhook.FailureFieldBodyTooLarge != httptransport.RoutineWebhookBodyField {
		t.Fatalf("routine webhook body field drift: adapter=%q transport=%q",
			projectassistantwebhook.FailureFieldBodyTooLarge, httptransport.RoutineWebhookBodyField)
	}
	if projectassistantwebhook.FailureFieldLimitsInvalid != httptransport.RoutineWebhookLimitsField {
		t.Fatalf("routine webhook limits field drift: adapter=%q transport=%q",
			projectassistantwebhook.FailureFieldLimitsInvalid, httptransport.RoutineWebhookLimitsField)
	}
	srv.SetVersion("dev-test")

	token, _, err := srv.CloudCredentials()
	if err != nil {
		t.Fatalf("CloudCredentials: %v", err)
	}
	h := srv.Handler()
	doReq := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:7799"+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. DoctorPort
	rec := doReq(http.MethodGet, "/v1/doctor")
	var doc contract.DoctorReport
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &doc) != nil || doc.Version != "dev-test" {
		t.Fatalf("/v1/doctor: %d %s", rec.Code, rec.Body.String())
	}

	// 2. JiraPort (must report connected from synthetic credential, never unwired failure)
	rec = doReq(http.MethodGet, "/v1/integrations/jira")
	var js httptransport.JiraStatus
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &js) != nil || js.State != "connected" || js.Account != "Dev User" {
		t.Fatalf("/v1/integrations/jira: %d %s", rec.Code, rec.Body.String())
	}

	// 3. SkillInstallPort
	rec = doReq(http.MethodGet, "/v1/skill")
	var skillReply contract.SkillReply
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &skillReply) != nil || len(skillReply.Targets) == 0 {
		t.Fatalf("/v1/skill: %d %s", rec.Code, rec.Body.String())
	}

	// 4. DesktopCapabilitiesFunc (via /v1/diagnostics.platform)
	rec = doReq(http.MethodGet, "/v1/diagnostics")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"global_hotkey"`) {
		t.Fatalf("/v1/diagnostics desktop capabilities missing: %d %s", rec.Code, rec.Body.String())
	}

	// 5. BootIDFunc (via /v1/sessions/restorable: must not report boot_unknown on macOS/Linux)
	rec = doReq(http.MethodGet, "/v1/sessions/restorable")
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1/sessions/restorable: %d %s", rec.Code, rec.Body.String())
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if strings.Contains(rec.Body.String(), `"boot_unknown"`) {
			t.Fatalf("bootid port not wired: %s", rec.Body.String())
		}
	}

	// 6. MachineUsagePort (must never return 501 machine_usage_unsupported on macOS/Linux)
	rec = doReq(http.MethodGet, "/v1/machine/usage")
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if rec.Code == http.StatusNotImplemented {
			t.Fatalf("machine usage port not wired: %d %s", rec.Code, rec.Body.String())
		}
	}

	// 7. Capacity pass verifies that the composed modules supply readings.
	capCtx, cancelCap := context.WithCancel(context.Background())
	srv.StartCapacity(capCtx)
	deadline := time.Now().Add(5 * time.Second)
	var panel contract.CapacityPanel
	for {
		rec = doReq(http.MethodGet, "/v1/capacity")
		if rec.Code != http.StatusOK {
			cancelCap()
			t.Fatalf("/v1/capacity: %d %s", rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &panel); err == nil && panel.Capacity.Beat.Passes >= 1 {
			break
		}
		if time.Now().After(deadline) {
			cancelCap()
			t.Fatal("timed out waiting for first capacity pass")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancelCap()

	entries := map[string]contract.CapacityEntry{}
	for _, e := range panel.Capacity.Entries {
		entries[e.Name] = e
	}
	for _, name := range []string{
		"diagnostics.doctor_history_rows", "cache.background_agents", "projects.codegraph_service_roots",
		"projects.ops_github_cache", "bots.server_probe_readers", "memory.entries", "projectsync.mirrored",
	} {
		e, ok := entries[name]
		if !ok || e.Used == nil {
			t.Fatalf("expected known capacity reading for %s, got %+v", name, e)
		}
	}

	// Verify skill install writes stubs cleanly under isolated HOME.
	rec = doReq(http.MethodPost, "/v1/skill/install")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"installed"`) {
		t.Fatalf("POST /v1/skill/install: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "clawdline", "SKILL.md")); err != nil {
		t.Fatalf("expected installed claude skill stub: %v", err)
	}

	// 8. API performance SQLite store wired via daemon.New
	perfCtx, cancelPerf := context.WithCancel(context.Background())
	stopPerf := srv.StartAPIPerformance(perfCtx)
	t.Cleanup(func() { cancelPerf(); stopPerf() })
	perfDeadline := time.Now().Add(5 * time.Second)
	for {
		rec = doReq(http.MethodGet, "/v1/api-performance")
		if rec.Code == http.StatusOK && strings.Contains(rec.Body.String(), `"storage_state":"ok"`) {
			break
		}
		if time.Now().After(perfDeadline) {
			t.Fatalf("/v1/api-performance never reached storage_state=ok: %d %s", rec.Code, rec.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 9. Refusal metrics SQLite store wired via daemon.New
	refCtx, cancelRef := context.WithCancel(context.Background())
	stopRef := srv.StartRefusalMetrics(refCtx)
	t.Cleanup(func() { cancelRef(); stopRef() })
	rec = doReq(http.MethodGet, "/v1/refusal-stats?hours=24")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"storage_state":"ok"`) {
		t.Fatalf("/v1/refusal-stats did not report storage_state=ok: %d %s", rec.Code, rec.Body.String())
	}

	// 10. Project Assistants production ports (RoutineWebhookPort, BotExtensionsPort, BotLoginProfilesFactory)
	verifyProjectAssistantProductionPorts(t, h, token)

	// 11. ProjectSyncPort (must answer 200 rather than 503 project_sync_unavailable)
	rec = doReq(http.MethodGet, "/v1/project-sync/manifest")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"project_sync_unavailable"`) {
		t.Fatalf("/v1/project-sync/manifest: %d %s", rec.Code, rec.Body.String())
	}

	// 12. ProjectLinksPort (wired cache.session_links returns live cache reading instead of unwired nil-port note)
	linksEntry, ok := entries["cache.session_links"]
	if !ok || linksEntry.Used == nil || linksEntry.Note == "nothing has asked where a project can be opened" {
		t.Fatalf("ProjectLinksPort not wired: cache.session_links = %+v", linksEntry)
	}
}

func TestDaemonNewWiresProjectAssistantPorts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", t.TempDir())

	cfg := config.Config{Dir: filepath.Join(home, "state"), Host: "127.0.0.1", Port: 7798}
	srv, err := daemon.New(cfg)
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.StopProjectAssistants(context.Background())
		_ = srv.StopCodeGraph(context.Background())
		_ = srv.CloseTaskResources()
		_ = srv.CloseComputer()
		srv.StopGitHub()
	})
	token, _, err := srv.CloudCredentials()
	if err != nil {
		t.Fatalf("CloudCredentials: %v", err)
	}
	verifyProjectAssistantProductionPorts(t, srv.Handler(), token)
}

func verifyProjectAssistantProductionPorts(t *testing.T, h http.Handler, token string) {
	t.Helper()
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:7799"+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Enable Project Assistants so extensions and login profiles initialize through the daemon ports.
	rec := do(http.MethodPost, "/v1/settings/project-assistants", `{"enabled":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable project assistants: %d %s", rec.Code, rec.Body.String())
	}

	// Read status to get the machine ID, then list bots to obtain the auto-created Lead Bot ID.
	rec = do(http.MethodGet, "/v1/project-assistants/status", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status read: %d %s", rec.Code, rec.Body.String())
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
		t.Fatalf("roster read: %d %s", rec.Code, rec.Body.String())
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

	// RoutineWebhookPort: oversized payload must hit the registered body limit (413 webhook_too_large),
	// never 500 webhook_unavailable (which signals an unwired port).
	oversized := strings.Repeat("x", 1<<20+16)
	rec = do(http.MethodPost, "/hooks/routines/routine-test-id", oversized)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), `"webhook_too_large"`) {
		t.Fatalf("RoutineWebhookPort not wired: expected 413 webhook_too_large, got %d %s", rec.Code, rec.Body.String())
	}

	// BotExtensionsPort: bot extensions read must succeed (200), never pa_unsupported/bot_extensions.
	rec = do(http.MethodGet, "/v1/project-assistants/"+botID+"/extensions?machine_id="+machineID+"&conversation_id="+convID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("BotExtensionsPort not wired: expected 200 on extensions, got %d %s", rec.Code, rec.Body.String())
	}

	// BotLoginProfilesFactory: login profiles read must succeed (200), never pa_unsupported/pa_disabled.
	rec = do(http.MethodGet, "/v1/project-assistants/"+botID+"/login-profiles?machine_id="+machineID+"&conversation_id="+convID+"&agent=codex", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("BotLoginProfilesFactory not wired: expected 200 on login-profiles, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestDaemonNewWiresBotNetworkAndUpdateChecker(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", t.TempDir())

	wantStamp := strings.Repeat("b", 40)
	var updateHits atomic.Int32
	updateHost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		updateHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"stamp":"` + wantStamp + `","committed_at":"2030-01-01T00:00:00Z"}`))
	}))
	t.Cleanup(updateHost.Close)
	t.Setenv(updatecheck.CheckEnv, "")
	t.Setenv(updatecheck.URLEnv, updateHost.URL)

	cloudBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"unreachable_test_stub"}`, http.StatusServiceUnavailable)
	}))
	t.Cleanup(cloudBackend.Close)

	makeServer := func(t *testing.T, name string, extra ...httptransport.Option) (*httptransport.Server, string) {
		t.Helper()
		dir := filepath.Join(home, name)
		keys, err := cloudkeys.Open(dir)
		if err != nil {
			t.Fatalf("cloudkeys.Open: %v", err)
		}
		devKey, err := domaincloud.NewDeviceKey(rand.Reader)
		if err != nil {
			t.Fatalf("NewDeviceKey: %v", err)
		}
		if err := keys.SaveDeviceKey(devKey); err != nil {
			t.Fatalf("SaveDeviceKey: %v", err)
		}
		relayURL := "ws" + strings.TrimPrefix(cloudBackend.URL, "http")
		id := cloud.Identity{
			AccountID:         "acct-test",
			MachineID:         "machine-test",
			MachineCredential: "cred-test",
			APIBase:           cloudBackend.URL,
		}
		if err := cloud.NewIdentityStore(keys.Dir()).Save(id); err != nil {
			t.Fatalf("Save identity: %v", err)
		}
		if _, err := nextconfig.Open(dir).Set(map[string]any{
			cloud.KeyEnabled:  true,
			cloud.KeyAPIBase:  cloudBackend.URL,
			cloud.KeyRelayURL: relayURL,
		}); err != nil {
			t.Fatalf("seed cloud settings: %v", err)
		}
		srv, err := daemon.New(config.Config{Dir: dir, Host: "127.0.0.1", Port: 7797}, extra...)
		if err != nil {
			t.Fatalf("daemon.New: %v", err)
		}
		t.Cleanup(func() {
			_ = srv.StopProjectAssistants(context.Background())
			_ = srv.StopCodeGraph(context.Background())
			_ = srv.CloseTaskResources()
			_ = srv.CloseComputer()
			srv.StopGitHub()
		})
		token, _, err := srv.CloudCredentials()
		if err != nil {
			t.Fatalf("CloudCredentials: %v", err)
		}
		return srv, token
	}

	do := func(h http.Handler, token, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:7797"+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Default daemon.New wires WithUpdateChecker and WithBotNetwork.
	srv, token := makeServer(t, "wired")
	h := srv.Handler()

	rec := do(h, token, http.MethodGet, "/v1/update/fresh", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/update/fresh: %d %s", rec.Code, rec.Body.String())
	}
	var st contract.UpdateStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode update status: %v", err)
	}
	if updateHits.Load() == 0 || st.Latest.Stamp != wantStamp {
		t.Fatalf("WithUpdateChecker not wired: hits=%d latest=%q want=%q", updateHits.Load(), st.Latest.Stamp, wantStamp)
	}

	rec = do(h, token, http.MethodPost, "/v1/settings/project-assistants", `{"enabled":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable project assistants: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(h, token, http.MethodPost, "/v1/bot-network/consents/auth-test-1/sync", "")
	if strings.Contains(rec.Body.String(), "bot_cloud_unconfigured") {
		t.Fatalf("WithBotNetwork not wired: got bot_cloud_unconfigured (%d %s)", rec.Code, rec.Body.String())
	}

	// 2. Removing WithUpdateChecker or WithBotNetwork degrades visibly so the test catches regressions.
	beforeHits := updateHits.Load()
	unwiredUpdate, unwiredUpdateToken := makeServer(t, "no-update", httptransport.WithUpdateChecker(nil))
	rec = do(unwiredUpdate.Handler(), unwiredUpdateToken, http.MethodGet, "/v1/update/fresh", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unwired /v1/update/fresh: %d %s", rec.Code, rec.Body.String())
	}
	var unwiredSt contract.UpdateStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &unwiredSt); err != nil {
		t.Fatalf("decode unwired update status: %v", err)
	}
	if updateHits.Load() != beforeHits || unwiredSt.Latest.Stamp != "" {
		t.Fatalf("expected nil UpdateChecker to skip fetch: hits delta=%d latest=%q", updateHits.Load()-beforeHits, unwiredSt.Latest.Stamp)
	}

	unwiredNet, unwiredNetToken := makeServer(t, "no-bot-net", httptransport.WithBotNetwork(nil))
	rec = do(unwiredNet.Handler(), unwiredNetToken, http.MethodPost, "/v1/settings/project-assistants", `{"enabled":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable project assistants (unwired net): %d %s", rec.Code, rec.Body.String())
	}
	rec = do(unwiredNet.Handler(), unwiredNetToken, http.MethodPost, "/v1/bot-network/consents/auth-test-1/sync", "")
	if !strings.Contains(rec.Body.String(), "bot_cloud_unconfigured") {
		t.Fatalf("expected nil BotNetworkPort to report bot_cloud_unconfigured, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. Default daemon.New wires WithBotACP (bots.server_probe_readers is Known=true),
	//    while overriding WithBotACP(nil) degrades it to Known=false.
	probeKnown := func(s *httptransport.Server, tok string) bool {
		t.Helper()
		capCtx, cancelCap := context.WithCancel(context.Background())
		s.StartCapacity(capCtx)
		defer cancelCap()
		h := s.Handler()
		deadline := time.Now().Add(5 * time.Second)
		for {
			r := do(h, tok, http.MethodGet, "/v1/capacity", "")
			if r.Code != http.StatusOK {
				t.Fatalf("GET /v1/capacity: %d %s", r.Code, r.Body.String())
			}
			var panel contract.CapacityPanel
			if err := json.Unmarshal(r.Body.Bytes(), &panel); err == nil && panel.Capacity.Beat.Passes >= 1 {
				for _, entry := range panel.Capacity.Entries {
					if entry.Name == "bots.server_probe_readers" {
						return entry.Used != nil
					}
				}
				t.Fatal("bots.server_probe_readers missing from /v1/capacity")
			}
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for capacity pass")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !probeKnown(srv, token) {
		t.Fatal("WithBotACP not wired by daemon.New: bots.server_probe_readers reported Known=false")
	}
	unwiredACP, unwiredACPToken := makeServer(t, "no-bot-acp", httptransport.WithBotACP(nil))
	if probeKnown(unwiredACP, unwiredACPToken) {
		t.Fatal("expected nil BotACPPort to report bots.server_probe_readers Known=false")
	}
}
