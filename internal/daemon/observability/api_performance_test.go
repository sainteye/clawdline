package observability

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/apiperfstore"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/domain/apiperformance"
	"github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const apiPerformanceBuild = "synthetic-api-performance"

// apiPerformanceFixture is GET /v1/api-performance behind the real gate,
// reading a running recorder on the fixture's state directory.
func apiPerformanceFixture(t *testing.T) (*Service, *gateFixture, http.Handler) {
	t.Helper()
	f := newGateFixture(t)
	rt := apiperformance.New(apiperformance.Options{Dir: f.dir, Build: apiPerformanceBuild,
		Limit:     func(name string) int64 { return httptransport.CapacityLimit("diagnostics.api_" + name) },
		OpenStore: apiperfstore.Open})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), apiperformance.MaxQuerySeconds*time.Second)
		defer cancel()
		_ = rt.Close(ctx)
	})
	s := New(f.dir)
	s.BindRuntime(Runtime{Performance: func() *apiperformance.Runtime { return rt }})
	return s, f, f.use(s)
}

func TestAPIPerformanceOwnerGateAndCloudDenial(t *testing.T) {
	_, f, h := apiPerformanceFixture(t)
	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"anonymous", nil, 401},
		{"unrelated", map[string]string{"Authorization": "Bearer unrelated"}, 401},
		{"task secret", map[string]string{"X-Clawdline-Task-Secret": "synthetic-task-secret"}, 401},
		{"machine", map[string]string{machineHeader: f.machine}, 403},
		{"paired reader", map[string]string{"Authorization": "Bearer " + f.read}, 200},
		{"local", map[string]string{"Authorization": "Bearer " + f.local}, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := call{method: "GET", path: "/v1/api-performance", headers: tc.headers}.do(h)
			if v.Code != tc.want || v.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%d %s cache=%s", v.Code, v.Body.String(), v.Header().Get("Cache-Control"))
			}
			if tc.want == 200 {
				var r apiperformance.Reading
				if err := json.Unmarshal(v.Body.Bytes(), &r); err != nil {
					t.Fatal(err)
				}
				if r.Source != "owner_local" || r.Schema != 1 || len(r.RecentMinutes) != 6 || r.Build != apiPerformanceBuild {
					t.Fatalf("contract: %+v", r)
				}
			}
		})
	}
	router := cloud.Router{Handler: h, Authorize: cloud.LocalAuthorizer(f.local, f.machine)}
	res, err := router.Do(context.Background(), cloudops.LocalRequest{Method: "GET", Path: "/v1/api-performance"})
	if err != nil || res.Status != 403 || refusalError(t, string(res.Body)) != "api_performance_owner_local" {
		t.Fatalf("cloud read: %+v %v", res, err)
	}
	if strings.Contains(string(res.Body), "boot_id") || strings.Contains(string(res.Body), "slow_routes") {
		t.Fatal("owner data leaked to Cloud")
	}
}

func TestAPIPerformanceVerifiedRemoteViewerUsesTheSameReadGate(t *testing.T) {
	_, f, h := apiPerformanceFixture(t)
	for _, tc := range []struct {
		name, token string
		want        int
	}{
		{"paired read-only", f.read, 200}, {"local authorizer", f.local, 200}, {"unrelated", "unrelated", 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := cloud.Router{Handler: h, Authorize: cloud.LocalAuthorizer(tc.token, f.machine)}
			res, err := router.Do(context.Background(), cloudops.LocalRequest{Method: "GET", Path: "/v1/api-performance", Query: map[string]string{"hours": "6"}, Viewer: "verified-paired-viewer"})
			if err != nil || res.Status != tc.want {
				t.Fatalf("remote read: %d %v", res.Status, err)
			}
		})
	}
}

func TestAPIPerformanceBoundedQueryHeadAndUnavailable(t *testing.T) {
	s, f, h := apiPerformanceFixture(t)
	auth := map[string]string{"Authorization": "Bearer " + f.read}
	for _, query := range []string{"hours=2", "hours=1&hours=6", "session=private", "until=-1", "until=9999999999999", "until=1", "x=" + strings.Repeat("z", 300), "hours=%zz"} {
		rec := call{method: "GET", path: "/v1/api-performance?" + query, headers: auth}.do(h)
		if rec.Code != 400 || refusalError(t, rec.Body.String()) != "api_performance_bad_query" {
			t.Fatalf("%s: %d %s", query, rec.Code, rec.Body.String())
		}
	}
	rec := call{method: "HEAD", path: "/v1/api-performance", headers: auth}.do(h)
	if rec.Code != 200 || rec.Body.Len() != 0 {
		t.Fatalf("HEAD: %d %s", rec.Code, rec.Body.String())
	}
	rec = call{method: "POST", path: "/v1/api-performance", headers: map[string]string{"Authorization": "Bearer " + f.local}}.do(h)
	if rec.Code != 405 {
		t.Fatalf("mutating local read: %d %s", rec.Code, rec.Body.String())
	}
	s.runtime.Performance = func() *apiperformance.Runtime { return nil }
	rec = call{method: "GET", path: "/v1/api-performance", headers: auth}.do(h)
	if rec.Code != 503 || refusalError(t, rec.Body.String()) != "api_performance_unavailable" {
		t.Fatalf("off: %d %s", rec.Code, rec.Body.String())
	}
}
