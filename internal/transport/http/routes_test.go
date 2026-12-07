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
