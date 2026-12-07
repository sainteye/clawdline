package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/contract"
)

// On 2026-09-21 a daemon ran for seven and a half hours without
// CLAWDLINE_NEXT_WEB. `/` said "this daemon does not own that route yet", which
// was not true — `/` is the console, and the daemon had not been told where its
// files were. It now says that, by name; a /v1 route nobody has written still
// says not_implemented.
func TestADaemonWithNoWebRootSaysSoAtItsFrontDoor(t *testing.T) {
	s := intSessNew(t)
	h := s.Handler()
	token, _ := intSessCredentials(t, s)

	for _, path := range []string{"/", "/index.html", "/app/js/main.js"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "127.0.0.1:7757"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var refusal struct {
			Error  string `json:"error"`
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &refusal)
		if rec.Code != http.StatusNotImplemented || refusal.Error != "no_web_root" ||
			!strings.Contains(refusal.Detail, "CLAWDLINE_NEXT_WEB") {
			t.Errorf("%s answered %d: %s", path, rec.Code, rec.Body)
		}
	}

	if rec := (intCoreCall{method: http.MethodGet, path: "/v1/a-route-nobody-has-written-yet", headers: map[string]string{"Authorization": "Bearer " + token}}).do(h); !strings.Contains(rec.Body.String(), `"not_implemented"`) {
		t.Errorf("an unowned /v1 route: %d %s", rec.Code, rec.Body)
	}

	// And /v1/diagnostics, this machine's own reading, carries the same answer.
	req := httptest.NewRequest(http.MethodGet, "/v1/diagnostics", nil)
	req.Host = "127.0.0.1:7757"
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var d contract.Diagnostics
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("diagnostics: %d %s", rec.Code, rec.Body)
	}
	if d.Console.State != contract.ConsoleStateNone || d.Console.Root != "" ||
		!strings.Contains(d.Console.Detail, "501 no_web_root") {
		t.Errorf("diagnostics.console: %+v", d.Console)
	}
}
