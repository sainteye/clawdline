package daemon_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/jiraissues"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon"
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
		_ = srv.StopCodeGraph(context.Background())
		_ = srv.CloseTaskResources()
		_ = srv.CloseComputer()
		srv.StopGitHub()
	})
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

	// 7. Capacity pass verifies SubagentsPort & DoctorPort & CodeGraphPort & OpsDocsPort measures are known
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
	for _, name := range []string{"diagnostics.doctor_history_rows", "cache.background_agents", "projects.codegraph_service_roots", "projects.ops_github_cache"} {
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
}
