package observability

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/adapters/refusalmetricsstore"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
)

func TestRefusalStatsRecordsGateCustomWritersBotAndCloud(t *testing.T) {
	dir := t.TempDir()
	srv, err := New(config.Config{Dir: dir, Port: 7727}, WithRefusalMetricsStore(refusalmetricsstore.Open), WithBotACP(testBotACPAdapter{}))
	if err != nil {
		t.Fatalf("New server failed: %v", err)
	}
	if err := srv.AuthReady(); err != nil {
		t.Fatalf("AuthReady failed: %v", err)
	}
	stop := srv.StartRefusalMetrics(context.Background())
	defer stop()

	localToken, err := srv.gate().auth.LocalToken()
	if err != nil {
		t.Fatalf("LocalToken: %v", err)
	}
	_, roToken, err := srv.gate().auth.AddDeviceWithPermission("ReadOnly Phone", true)
	if err != nil {
		t.Fatalf("AddDeviceWithPermission: %v", err)
	}
	machineToken, err := srv.gate().files.MachineToken()
	if err != nil {
		t.Fatalf("MachineToken: %v", err)
	}

	h := srv.Handler()

	// 1. Unauthorized anonymous request (401)
	req1 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7727/v1/sessions", nil)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec1.Code)
	}

	// 2. Orchestrator token on non-machineScoped route (403 gate.machine_scope, caller=orchestrator)
	req2 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7727/v1/diagnostics", nil)
	req2.Header.Set("X-Clawdline-Orchestrator", machineToken)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec2.Code)
	}

	// 3. Read-only paired device attempting write (403 gate.write_readonly, caller=device_readonly)
	req3 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7727/v1/settings/default-models", strings.NewReader(`{}`))
	req3.Header.Set("Authorization", "Bearer "+roToken)
	req3.Header.Set("Content-Type", "application/json")
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec3.Code)
	}

	// 4. Custom writeAuthRefusal 400 (previously dropped by logRefusal!)
	req4 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7727/v1/auth/password", strings.NewReader(`{}`))
	req4.Header.Set("Content-Type", "application/json")
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rec4.Code)
	}

	// 5. Bot MCP tool refusal observer
	projectassistantacp.NotifyToolRefusalForTest("bot-1", "message_work", "pa_scope_denied", "scope")

	// 6. Cloud-layer refusal
	srv.RecordCloudRefusal(403, "read_only_channel", "send", "mac_preflight", "")

	// Query GET /v1/refusal-stats with local token
	qReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7727/v1/refusal-stats?hours=24", nil)
	qReq.Header.Set("Authorization", "Bearer "+localToken)
	qRec := httptest.NewRecorder()
	h.ServeHTTP(qRec, qReq)
	if qRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /v1/refusal-stats, got %d: %s", qRec.Code, qRec.Body.String())
	}

	var sum refusalmetrics.Summary
	if err := json.Unmarshal(qRec.Body.Bytes(), &sum); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if sum.Totals.Total != 6 {
		t.Fatalf("expected 6 total recorded events, got %d (%+v)", sum.Totals.Total, sum.Totals)
	}
	if sum.Totals.PermissionDenied != 5 || sum.Totals.Error != 1 {
		t.Fatalf("expected 5 permission_denied and 1 error, got %+v", sum.Totals)
	}

	// Verify gate attribution preserved orchestrator & device_readonly & bad_request code!
	seenOrchestrator := false
	seenReadOnly := false
	for _, row := range sum.TopPermissions {
		if row.Caller == "orchestrator" && row.Code == "forbidden" && row.Rule == "gate.machine_scope" {
			seenOrchestrator = true
		}
		if row.Caller == "device_readonly" && row.Code == "forbidden" && row.Rule == "gate.write_readonly" {
			seenReadOnly = true
		}
	}
	if !seenOrchestrator {
		t.Fatalf("missing orchestrator gate.machine_scope row in %+v", sum.TopPermissions)
	}
	if !seenReadOnly {
		t.Fatalf("missing device_readonly gate.write_readonly row in %+v", sum.TopPermissions)
	}
	if len(sum.TopErrors) != 1 || sum.TopErrors[0].Code != "bad_request" {
		t.Fatalf("expected bad_request in top_errors, got %+v", sum.TopErrors)
	}

	// Verify read-only device CAN read /v1/refusal-stats (owner-local read capability)
	roReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7727/v1/refusal-stats?hours=1", nil)
	roReq.Header.Set("Authorization", "Bearer "+roToken)
	roRec := httptest.NewRecorder()
	h.ServeHTTP(roRec, roReq)
	if roRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for read-only paired device, got %d", roRec.Code)
	}

	// Verify unauthenticated request is refused
	noAuthReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7727/v1/refusal-stats", nil)
	noAuthRec := httptest.NewRecorder()
	h.ServeHTTP(noAuthRec, noAuthReq)
	if noAuthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", noAuthRec.Code)
	}
	if !strings.Contains(noAuthRec.Body.String(), "local-token") {
		t.Fatalf("expected non-machine-scoped 401 to guide toward local-token, got %s", noAuthRec.Body.String())
	}

	// Verify machine-scoped 401 still points to orchestrator-token
	orchNoAuthReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7727/v1/orchestrator/tasks/t1", nil)
	orchNoAuthRec := httptest.NewRecorder()
	h.ServeHTTP(orchNoAuthRec, orchNoAuthReq)
	if orchNoAuthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth on orchestrator route, got %d", orchNoAuthRec.Code)
	}
	if !strings.Contains(orchNoAuthRec.Body.String(), "orchestrator-token") {
		t.Fatalf("expected machine-scoped 401 to guide toward orchestrator-token, got %s", orchNoAuthRec.Body.String())
	}

	// Verify routes that call MarkRefusal record their typed refusal code instead of http_403
	// (full /v1/computer/commands integration is verified in internal/daemon/routes_test.go).
	srv.ensureExt().extraRoutes = append(srv.ensureExt().extraRoutes, route{
		Route:  Route{Method: "*", Pattern: "/v1/test-typed-refusal"},
		policy: policyMachine,
		handle: func(w http.ResponseWriter, r *http.Request) {
			MarkRefusal(w, "typed_custom_refusal", "")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"code":"typed_custom_refusal"}`))
		},
	})
	h = srv.Handler()
	compReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7727/v1/test-typed-refusal", strings.NewReader(`{}`))
	compReq.Header.Set("X-Clawdline-Orchestrator", machineToken)
	compReq.Header.Set("Content-Type", "application/json")
	compRec := httptest.NewRecorder()
	h.ServeHTTP(compRec, compReq)
	if compRec.Code != http.StatusBadRequest {
		t.Fatalf("unexpected typed refusal status %d: %s", compRec.Code, compRec.Body.String())
	}
	var compBody struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(compRec.Body.Bytes(), &compBody); err != nil || compBody.Code != "typed_custom_refusal" {
		t.Fatalf("expected typed error code in response, got %s", compRec.Body.String())
	}
	qReq2 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7727/v1/refusal-stats?hours=24", nil)
	qReq2.Header.Set("Authorization", "Bearer "+localToken)
	qRec2 := httptest.NewRecorder()
	h.ServeHTTP(qRec2, qReq2)
	if qRec2.Code != http.StatusOK {
		t.Fatalf("expected 200 from /v1/refusal-stats, got %d", qRec2.Code)
	}
	var sum2 refusalmetrics.Summary
	if err := json.Unmarshal(qRec2.Body.Bytes(), &sum2); err != nil {
		t.Fatalf("decode summary2: %v", err)
	}
	foundComp := 0
	for _, row := range sum2.Recent {
		if row.Target == "POST /v1/test-typed-refusal" {
			foundComp++
			if row.Code != compBody.Code || strings.HasPrefix(row.Code, "http_") {
				t.Fatalf("typed error code mismatch: got %q, want %q (%+v)", row.Code, compBody.Code, row)
			}
		}
	}
	if foundComp != 1 {
		t.Fatalf("expected exactly 1 recorded POST /v1/test-typed-refusal refusal, got %d", foundComp)
	}

	// Verify codegraph stays named in routeKey instead of collapsing to /:id
	if got := routeKey(http.MethodGet, "/v1/sessions/", "/v1/sessions/s1/codegraph"); got != "GET /v1/sessions/:id/codegraph" {
		t.Fatalf("routeKey for session codegraph = %q", got)
	}
	if got := routeKey(http.MethodGet, "/v1/projects/", "/v1/projects/p1/codegraph"); got != "GET /v1/projects/:id/codegraph" {
		t.Fatalf("routeKey for project codegraph = %q", got)
	}

	// Verify unauthenticated GET and HEAD /apple-touch-icon*.png serve icon-192.png (200) through real handler
	webDir := t.TempDir()
	pngStub := []byte("\x89PNG\r\n\x1a\nicon-stub")
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "icon-192.png"), pngStub, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAWDLINE_NEXT_WEB", webDir)
	srvIcon, err := New(config.Config{Dir: t.TempDir(), Port: 7727})
	if err != nil {
		t.Fatalf("New icon server: %v", err)
	}
	if err := srvIcon.AuthReady(); err != nil {
		t.Fatalf("AuthReady icon server: %v", err)
	}
	hIcon := srvIcon.Handler()
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/apple-touch-icon.png"},
		{http.MethodHead, "/apple-touch-icon-precomposed.png"},
		{http.MethodGet, "/apple-touch-icon-180x180.png"},
	} {
		req := httptest.NewRequest(tc.method, "http://127.0.0.1:7727"+tc.path, nil)
		rec := httptest.NewRecorder()
		hIcon.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d, want 200 (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if tc.method == http.MethodGet && rec.Body.String() != string(pngStub) {
			t.Fatalf("%s %s body mismatch", tc.method, tc.path)
		}
	}

	// Verify cancelled roster read maps to 503 pa_offline instead of 500 pa_outcome_unknown
	cancelRec := httptest.NewRecorder()
	paWriteHTTPFailure(cancelRec, paReadViewFailure(context.Canceled, "roster_query"))
	if cancelRec.Code != http.StatusServiceUnavailable || !strings.Contains(cancelRec.Body.String(), `"pa_offline"`) {
		t.Fatalf("expected 503 pa_offline for cancelled roster query, got %d: %s", cancelRec.Code, cancelRec.Body.String())
	}
	_ = auth.Read
}
