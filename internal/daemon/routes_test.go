package daemon

import ()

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
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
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
	srv := intSessNew(t)
	if err := httptransport.VerifyDeclaredPolicies(srv.Server); err != nil {
		t.Fatal(err)
	}
	if assembled := srv.Routes(); !reflect.DeepEqual(assembled, written) {
		t.Errorf("assembled routes differ from the contract: only assembled %v, only in contract %v",
			diffRoutes(assembled, written), diffRoutes(written, assembled))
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

func TestDaemonEventStreamPublishesSessionAndTaskSnapshots(t *testing.T) {
	srv, err := New(config.Config{Dir: t.TempDir(), Host: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Store(srv).Close() })
	t.Cleanup(func() { _ = srv.Close() })
	local, _, err := srv.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+local)
	rec := &snapshotStreamRecorder{ResponseRecorder: httptest.NewRecorder(), cancel: cancel}
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("event stream HTTP %d, headers %v", rec.Code, rec.Header())
	}
	var haveSessions, haveTasks bool
	for frame := range strings.SplitSeq(rec.Body.String(), "\n\n") {
		switch {
		case strings.HasPrefix(frame, "event: sessions\nid: "):
			var payload struct{ Scan contract.Scan }
			_, raw, _ := strings.Cut(frame, "\ndata: ")
			if err := json.Unmarshal([]byte(raw), &payload); err != nil || payload.Scan.Generation <= 0 {
				t.Fatalf("Session snapshot has no generation: %q (%v)", frame, err)
			}
			haveSessions = true
		case strings.HasPrefix(frame, "event: orchestrator\ndata: "):
			var payload contract.TaskList
			if err := json.Unmarshal([]byte(strings.TrimPrefix(frame, "event: orchestrator\ndata: ")), &payload); err != nil {
				t.Fatalf("Task snapshot cannot be decoded: %v", err)
			}
			haveTasks = true
		}
	}
	if !haveSessions || !haveTasks {
		t.Fatalf("initial stream missed a snapshot: %s", rec.Body)
	}
}

type snapshotStreamRecorder struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (r *snapshotStreamRecorder) Flush() {
	r.ResponseRecorder.Flush()
	if strings.Contains(r.Body.String(), "event: orchestrator\n") {
		r.cancel()
	}
}

func TestDaemonSecretHandoffLeavesOnlyAReceiptInTheNoteList(t *testing.T) {
	cfg := config.Config{Dir: t.TempDir(), Host: "127.0.0.1", Port: 7798}
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Store(srv).Close() })
	t.Cleanup(func() { _ = srv.Close() })
	local, machine, err := srv.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	const target = "10000000-0000-4000-8000-000000000002"
	note, _, err := app.NewHumanInterventions(&Store(srv).Work.Items, &Store(srv).Work.Workflow).Create(t.Context(), app.CreateHumanIntervention{
		SourceConversation: "10000000-0000-4000-8000-000000000001",
		TargetConversation: target, TargetSession: "%2", Kind: "secret",
		Title: "Synthetic credential", Summary: "A fixture needs a value.",
		Action: "Paste the fixture value.", Reason: "The test needs it.",
	}, store.ReceiptKey{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()
	request := func(method, path, body string, asMachine bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:7798"+path, strings.NewReader(body))
		if asMachine {
			req.Header.Set("X-Clawdline-Orchestrator", machine)
		} else {
			req.Header.Set("Authorization", "Bearer "+local)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "synthetic-handoff")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	const value = "synthetic-handoff-value"
	path := "/v1/work/v2/human-interventions/conversation:" + target
	if rec := request(http.MethodPost, path+"/"+note.ID+"/handoff", `{"value":"`+value+`"}`, true); rec.Code != http.StatusForbidden {
		t.Fatalf("machine submission: %d %s", rec.Code, rec.Body)
	}
	rec := request(http.MethodPost, path+"/"+note.ID+"/handoff", `{"value":"`+value+`"}`, false)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || strings.Contains(rec.Body.String(), value) {
		t.Fatalf("handoff receipt: %d %s", rec.Code, rec.Body)
	}
	rec = request(http.MethodGet, path, "", false)
	var out struct {
		Rows []struct {
			ID             string `json:"id"`
			ResolvedAt     *int64 `json:"resolved_at"`
			SecretReceived bool   `json:"secret_received"`
		} `json:"rows"`
	}
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), value) ||
		json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Rows) != 1 ||
		out.Rows[0].ID != note.ID || out.Rows[0].ResolvedAt == nil || out.Rows[0].SecretReceived {
		t.Fatalf("handoff note: %d %s", rec.Code, rec.Body)
	}
}

func TestDaemonVoiceRoutesShareSettingsAndRecapMode(t *testing.T) {
	cfg := config.Config{Dir: t.TempDir(), Host: "127.0.0.1", Port: 7798}
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Store(srv).Close() })
	t.Cleanup(func() { _ = srv.Close() })
	if routes := srv.Routes(); !reflect.DeepEqual(routes, Routes()) {
		t.Fatalf("mounted and static routes differ: %v and %v", diffRoutes(routes, Routes()), diffRoutes(Routes(), routes))
	}
	local, _, err := srv.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()
	call := func(method, path, body string) string {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1:7798"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+local)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	call(http.MethodPost, "/v1/settings/voice", `{"voice_vocabulary":["Clawdline"]}`)
	if settings := call(http.MethodGet, "/v1/settings", ""); !strings.Contains(settings, `"voice_vocabulary":["Clawdline"]`) {
		t.Fatalf("general settings did not see the voice settings write: %s", settings)
	}
	for _, tc := range []struct {
		mode string
		on   bool
	}{
		{"on_demand", true},
		{"off", false},
	} {
		call(http.MethodPost, "/v1/settings/copilot", `{"session_recaps":"`+tc.mode+`"}`)
		if on := SessionRecapsOn(srv); on != tc.on {
			t.Fatalf("the recap book after setting %q: enabled = %v", tc.mode, on)
		}
	}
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
	t.Cleanup(func() { _ = srv.Close() })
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
