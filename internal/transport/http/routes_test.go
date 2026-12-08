package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
)

type rawWriteTestModule struct{ testRouteModule }

func (m rawWriteTestModule) HandleRawPath(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	w.WriteHeader(http.StatusAccepted)
	return true
}

func TestRawWriteModuleCannotBypassBodyLimits(t *testing.T) {
	const pattern = "/v1/synthetic-raw-write"
	module := rawWriteTestModule{testRouteModule{{
		Route:  Route{Method: http.MethodPost, Pattern: pattern},
		Policy: PolicyDeviceDefault,
		Handle: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) },
	}}}
	cfg := config.Config{Dir: t.TempDir(), Port: 7757}
	server := newTransportTestServer(t, cfg, WithRouteModule(module))
	router, gate, err := NewRouter(cfg, GateOptions{OpenDeviceFiles: openTestDeviceFiles}, module)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	token, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		handler http.Handler
	}{
		{"server", server.Handler()},
		{"standalone", router},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rec := ask2(t, tc.handler, token, http.MethodPost, pattern); rec.Code != http.StatusAccepted {
				t.Fatalf("small body did not reach the raw handler: %d %s", rec.Code, rec.Body)
			}
			for _, route := range []struct {
				path   string
				status int
			}{
				{pattern, http.StatusRequestEntityTooLarge},
				{"/v1/unregistered-raw-write", http.StatusNotImplemented},
			} {
				for _, chunked := range []bool{false, true} {
					req := httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(strings.Repeat("x", commandBodyLimit+1)))
					req.Host = "127.0.0.1:7757"
					req.Header.Set("Authorization", "Bearer "+token)
					req.Header.Set("Content-Type", "application/json")
					if chunked {
						req.ContentLength = -1
					}
					rec := httptest.NewRecorder()
					tc.handler.ServeHTTP(rec, req)
					if rec.Code != route.status || (route.status == http.StatusRequestEntityTooLarge && refusalCode(rec) != "body_too_large") {
						t.Errorf("%s (chunked=%v): %d %s", route.path, chunked, rec.Code, rec.Body)
					}
				}
			}
		})
	}
}

func TestUnknownAuthSubrouteUsesTheFallbackRefusal(t *testing.T) {
	h, token := transportFixture(t)
	for _, path := range []string{"/v1/unregistered", "/v1/auth/nosuch"} {
		rec := ask2(t, h, token, http.MethodGet, path)
		var refusal contract.Refusal
		if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil ||
			rec.Code != http.StatusNotImplemented || refusal.Error != "not_implemented" || refusal.Route != path {
			t.Errorf("%s answered %d: %s", path, rec.Code, rec.Body)
		}
	}
}

// Health says which build answered and which routes it has, so a console can
// tell a machine to update before it asks for what the machine lacks.
func TestHealthSaysTheVersionAndTheAPILevel(t *testing.T) {
	withoutInheritedNextEnv(t)
	t.Setenv("CLAWDLINE_NEXT_WEB", "")
	s := newTransportTestServer(t, config.Config{Dir: t.TempDir(), Port: 7757})
	s.SetVersion("v9.9.9-test")
	rec := ask2(t, s.Handler(), "", http.MethodGet, "/v1/health")
	var health contract.Health
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("health: %d %s", rec.Code, rec.Body)
	}
	if health.Version != "v9.9.9-test" || health.APILevel != APILevel {
		t.Errorf("health says version %q and api_level %d: %s", health.Version, health.APILevel, rec.Body)
	}
}

func ask2(t *testing.T, h http.Handler, token, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	req.Host = "127.0.0.1:7757"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if method == http.MethodPost || method == http.MethodDelete {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
