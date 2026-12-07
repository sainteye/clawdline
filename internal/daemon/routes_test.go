package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The complete route table assembled by daemon.New (core transport + vertical
// feature modules) must agree with api/v1/routes.json and APILevel.
func TestRouteTableMatchesRoutesJSON(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "api", "v1", "routes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		APILevel int `json:"api_level"`
		Routes   []struct {
			Method  string `json:"method"`
			Pattern string `json:"pattern"`
		} `json:"routes"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	written := make([]httptransport.Route, 0, len(file.Routes))
	for _, r := range file.Routes {
		written = append(written, httptransport.Route{Method: r.Method, Pattern: r.Pattern})
	}
	if table := Routes(); !reflect.DeepEqual(table, written) {
		inTable, inFile := diffRoutes(table, written), diffRoutes(written, table)
		t.Errorf("daemon.Routes() and api/v1/routes.json differ: only in table %v, only in file %v; "+
			"raise APILevel if a route was added or removed, then run: go run ./tools/contract-gen", inTable, inFile)
	}
	if file.APILevel != httptransport.APILevel {
		t.Errorf("api/v1/routes.json is at api_level %d and APILevel is %d; run: go run ./tools/contract-gen", file.APILevel, httptransport.APILevel)
	}
}

func diffRoutes(a, b []httptransport.Route) []httptransport.Route {
	in := map[httptransport.Route]bool{}
	for _, r := range b {
		in[r] = true
	}
	var out []httptransport.Route
	for _, r := range a {
		if !in[r] {
			out = append(out, r)
		}
	}
	return out
}

// Verify that computer control module routes mounted via WithRouteModule record
// their typed refusal codes in /v1/refusal-stats through the full daemon Handler.
func TestDaemonComputerRefusalStatsRecorded(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	cfg := config.Config{Dir: dir, Host: "127.0.0.1", Port: 7798}
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.CloseComputer() })
	stopMetrics := srv.StartRefusalMetrics(context.Background())
	defer stopMetrics()
	localToken, machineToken, err := srv.CloudCredentials()
	if err != nil {
		t.Fatalf("CloudCredentials: %v", err)
	}
	h := srv.Handler()
	compReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7798/v1/computer/commands", strings.NewReader(`{}`))
	compReq.Header.Set("X-Clawdline-Orchestrator", machineToken)
	compReq.Header.Set("Content-Type", "application/json")
	compRec := httptest.NewRecorder()
	h.ServeHTTP(compRec, compReq)
	if compRec.Code != http.StatusBadRequest && compRec.Code != http.StatusForbidden && compRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unexpected computer status %d: %s", compRec.Code, compRec.Body.String())
	}
	var compBody struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(compRec.Body.Bytes(), &compBody); err != nil || compBody.Code == "" {
		t.Fatalf("expected typed computer error code, got %s", compRec.Body.String())
	}
	qReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7798/v1/refusal-stats?hours=24", nil)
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
	found := 0
	for _, row := range sum.Recent {
		if row.Target == "POST /v1/computer/commands" {
			found++
			if row.Code != compBody.Code || strings.HasPrefix(row.Code, "http_") {
				t.Fatalf("computer refusal mismatch: got %q, want %q (%+v)", row.Code, compBody.Code, row)
			}
		}
	}
	if found != 1 {
		t.Fatalf("expected 1 recorded POST /v1/computer/commands refusal, got %d", found)
	}
}
