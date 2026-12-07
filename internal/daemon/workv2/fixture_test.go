package workv2

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type testRoutes []httptransport.RouteSpec

func (r testRoutes) Routes() []httptransport.RouteSpec { return r }

func testRoute(pattern string, policy httptransport.RoutePolicy, handler http.HandlerFunc) httptransport.RouteSpec {
	return httptransport.RouteSpec{
		Route:  httptransport.Route{Method: "*", Pattern: pattern},
		Handle: handler,
		Policy: policy,
	}
}

type workFixture struct {
	handler        http.Handler
	local, machine string
}

func newWorkFixture(t *testing.T, dir string, service *Service, extra ...httptransport.RouteSpec) workFixture {
	t.Helper()
	handler, gate, err := httptransport.NewRouter(config.Config{Dir: dir, Port: 7757}, service, testRoutes(extra))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	local, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	machine, err := gate.MachineToken()
	if err != nil {
		t.Fatal(err)
	}
	return workFixture{handler: handler, local: local, machine: machine}
}

func (f workFixture) person(method, path, body, key string) *http.Request {
	r := newRequest(method, path, body, key)
	r.Header.Set("Authorization", "Bearer "+f.local)
	return r
}

func (f workFixture) agent(method, path, body, key string) *http.Request {
	r := newRequest(method, path, body, key)
	r.Header.Set("X-Clawdline-Orchestrator", f.machine)
	return r
}

func newRequest(method, path, body, key string) *http.Request {
	r := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	return r
}

func (f workFixture) serve(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

func codeOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	if code := httptransport.ExtractRefusalCode(w.Body.Bytes()); code != "" {
		return code
	}
	t.Fatalf("expected a refusal code: %d %s", w.Code, w.Body)
	return ""
}
