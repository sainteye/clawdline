package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/contract"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Through the whole daemon: what a session id, a document name and a query
// carried never reaches /v1/diagnostics.routes.
func TestRouteStatsNeverNameASession(t *testing.T) {
	p := intSessShellPane(t.TempDir())
	_, handler, local, _ := intSessWholeServer(t, p, p)
	ask := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "127.0.0.1:7757"
		req.Header.Set("Authorization", "Bearer "+local)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	for _, path := range []string{
		"/v1/sessions/%250/info",
		"/v1/sessions/sess-SECRETID42/info?text=PRIVATEWORDS",
		"/v1/sessions/sess-SECRETID42/documents/PRIVATEFILE.md",
		"/v1/transcript?session=sess-SECRETID42&q=PRIVATEWORDS",
	} {
		ask(path)
	}
	rec := ask("/v1/diagnostics")
	var diag contract.Diagnostics
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &diag) != nil || diag.Routes == nil {
		t.Fatalf("diagnostics: %d %s", rec.Code, rec.Body)
	}
	routes, _ := json.Marshal(diag.Routes)
	for _, secret := range []string{"SECRETID42", "PRIVATEWORDS", "PRIVATEFILE", "%250", "%0"} {
		if strings.Contains(string(routes), secret) {
			t.Errorf("routes named %q: %s", secret, routes)
		}
	}
	seen := map[string]int64{}
	for _, r := range diag.Routes.Routes {
		seen[r.Method+" "+r.Route] = r.Count
	}
	if seen["GET /v1/sessions/:id/info"] != 2 || seen["GET /v1/transcript"] != 1 ||
		seen["GET /v1/sessions/:id/documents/:id"] != 1 {
		t.Fatalf("rows: %v", seen)
	}
	if diag.Routes.Since == 0 || diag.Routes.LatencySamples != httptransport.MaxRouteLatencySamples {
		t.Fatalf("the block: %+v", diag.Routes)
	}
}
