package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
)

// withoutInheritedNextEnv unsets every CLAWDLINE_NEXT_* variable for the rest
// of the test and restores it afterwards: every Session Clawdline opens carries
// some into whatever it runs. Call it before the test sets the variables it
// means.
func withoutInheritedNextEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "CLAWDLINE_NEXT_") {
			t.Setenv(name, "") // registers the restore
			_ = os.Unsetenv(name)
		}
	}
}

func transportFixture(t *testing.T) (http.Handler, string) {
	t.Helper()
	t.Setenv("CLAWDLINE_NEXT_WEB", "")
	s := newTransportTestServer(t, config.Config{Dir: t.TempDir(), Host: "127.0.0.1", Port: 7757})
	local, _, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	return s.Handler(), local
}

func askUnowned(t *testing.T, h http.Handler, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/v1/a-route-nobody-has-written-yet", nil)
	req.Host = "127.0.0.1:7757"
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// A route this daemon has not taken over says its own name.
func TestAnUnownedRouteNamesItself(t *testing.T) {
	withoutInheritedNextEnv(t)
	h, token := transportFixture(t)

	rec := askUnowned(t, h, token)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("an unowned route answered %d, not 501: %s", rec.Code, rec.Body)
	}
	var refusal struct {
		Error string `json:"error"`
		Route string `json:"route"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil {
		t.Fatalf("the refusal is not json: %s", rec.Body)
	}
	if refusal.Error != "not_implemented" {
		t.Errorf("the refusal is %q, not not_implemented: %s", refusal.Error, rec.Body)
	}
	if refusal.Route != "/v1/a-route-nobody-has-written-yet" {
		t.Errorf("the refusal does not name the route: %s", rec.Body)
	}
}
