package observability

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/refusalmetricsstore"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
	"github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// refusalStatsFixture is GET /v1/refusal-stats behind the real gate, reading
// a running recorder that already holds one permission refusal and one error.
// What the gate, custom writers, Bot tools and Cloud record is tested where
// they record it (internal/transport/http refusal_recording_test.go).
func refusalStatsFixture(t *testing.T) (*Service, *gateFixture, http.Handler) {
	t.Helper()
	f := newGateFixture(t)
	rt := refusalmetrics.New(refusalmetrics.Options{Dir: f.dir, Build: "synthetic-refusal-stats",
		Limit:     func(name string) int64 { return httptransport.CapacityLimit("diagnostics.refusal_" + name) },
		OpenStore: refusalmetricsstore.Open})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), refusalmetrics.MaxQuerySeconds*time.Second)
		defer cancel()
		_ = rt.Close(ctx)
	})
	rt.Record(refusalmetrics.Event{Source: refusalmetrics.SourceHTTP, Status: 403, Code: "forbidden", Target: "GET /v1/sessions", Caller: "device_readonly", Rule: "gate.write_readonly"})
	rt.Record(refusalmetrics.Event{Source: refusalmetrics.SourceHTTP, Status: 400, Code: "bad_request", Target: "POST /v1/auth/password", Caller: "anonymous"})
	s := New(f.dir)
	s.BindRuntime(Runtime{Refusals: func() *refusalmetrics.Runtime { return rt }})
	return s, f, f.use(s)
}

func TestRefusalStatsAreReadByPairedReadersOnly(t *testing.T) {
	s, f, h := refusalStatsFixture(t)
	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"anonymous", nil, http.StatusUnauthorized},
		{"machine", map[string]string{machineHeader: f.machine}, http.StatusForbidden},
		{"paired reader", map[string]string{"Authorization": "Bearer " + f.read}, http.StatusOK},
		{"local", map[string]string{"Authorization": "Bearer " + f.local}, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := call{method: http.MethodGet, path: "/v1/refusal-stats?hours=24", headers: tc.headers}.do(h)
			if rec.Code != tc.want || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%d %s cache=%s", rec.Code, rec.Body, rec.Header().Get("Cache-Control"))
			}
		})
	}
	auth := map[string]string{"Authorization": "Bearer " + f.local}
	var sum refusalmetrics.Summary
	for deadline := time.Now().Add(2 * time.Second); ; {
		rec := call{method: http.MethodGet, path: "/v1/refusal-stats?hours=24", headers: auth}.do(h)
		if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("read: %d %s", rec.Code, rec.Body)
		}
		if sum.Totals.Total == 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if sum.Totals.Total != 2 || sum.Totals.PermissionDenied != 1 || sum.Totals.Error != 1 {
		t.Fatalf("summary: %+v", sum.Totals)
	}
	for _, query := range []string{"hours=2", "source=nowhere", "kind=other", "recent_limit=0", "extra=1"} {
		rec := call{method: http.MethodGet, path: "/v1/refusal-stats?" + query, headers: auth}.do(h)
		if rec.Code != http.StatusBadRequest || refusalError(t, rec.Body.String()) != "refusal_stats_bad_query" {
			t.Fatalf("%s: %d %s", query, rec.Code, rec.Body)
		}
	}
	if rec := (call{method: http.MethodPost, path: "/v1/refusal-stats", headers: auth}).do(h); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d %s", rec.Code, rec.Body)
	}
	router := cloud.Router{Handler: h, Authorize: cloud.LocalAuthorizer(f.local, f.machine)}
	res, err := router.Do(context.Background(), cloudops.LocalRequest{Method: "GET", Path: "/v1/refusal-stats"})
	if err != nil || res.Status != http.StatusForbidden || refusalError(t, string(res.Body)) != "refusal_stats_owner_local" {
		t.Fatalf("cloud read: %+v %v", res, err)
	}
	s.runtime.Refusals = func() *refusalmetrics.Runtime { return nil }
	rec := call{method: http.MethodGet, path: "/v1/refusal-stats", headers: auth}.do(h)
	if rec.Code != http.StatusServiceUnavailable || refusalError(t, rec.Body.String()) != "refusal_stats_unavailable" {
		t.Fatalf("off: %d %s", rec.Code, rec.Body)
	}
}
