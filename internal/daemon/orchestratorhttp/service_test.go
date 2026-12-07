package orchestratorhttp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func serve(t *testing.T, h http.Handler, method, path, token, body string, machine bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	req.Host = "127.0.0.1:7757"
	if machine {
		req.Header.Set("X-Clawdline-Orchestrator", token)
	} else if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// The moved coordination routes are served through the real gate without a
// Server: a write needs the orchestrator token, and a route that runs before
// the composition root binds a broker refuses instead of panicking.
func TestCoordinationRoutesNeedTheMachineTokenAndABoundBroker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	h, g, err := httptransport.NewRouter(config.Config{Dir: dir, Port: 7757}, New(Runtime{}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	local, err := g.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	machine, err := g.MachineToken()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/orchestrator/waits", "/v1/orchestrator/completions", "/v1/orchestrator/detached-tasks"} {
		if rec := serve(t, h, http.MethodPost, path, local, `{}`, false); rec.Code != http.StatusForbidden {
			t.Fatalf("POST %s with the local token = %d %s, want 403", path, rec.Code, rec.Body)
		}
		rec := serve(t, h, http.MethodPost, path, machine, `{}`, true)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "store_unavailable") {
			t.Fatalf("POST %s without a broker = %d %s, want 503 store_unavailable", path, rec.Code, rec.Body)
		}
	}
}

func TestStaticRoutesNameEveryMovedPattern(t *testing.T) {
	got := map[string]bool{}
	for _, r := range StaticRoutes() {
		got[r.Pattern] = true
	}
	for _, p := range []string{"/v1/orchestrator/waits", "/v1/orchestrator/waits/", "/v1/orchestrator/completions", "/v1/orchestrator/completions/",
		"/v1/orchestrator/detached-tasks"} {
		if !got[p] {
			t.Fatalf("StaticRoutes lacks %s", p)
		}
	}
}
