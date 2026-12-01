package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
)

func TestRefusalStatsRecordsGateCustomWritersBotAndCloud(t *testing.T) {
	dir := t.TempDir()
	srv, err := New(config.Config{Dir: dir, Port: 7727})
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
	_ = auth.Read
}
