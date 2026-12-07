package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// /v1/sessions is answered here whatever the environment says: the session
// list is the product.
func TestSessionsAreAnsweredByThisDaemon(t *testing.T) {
	s := intSessNew(t)
	h := s.Handler()
	token, _ := intSessCredentials(t, s)

	req := httptest.NewRequest(http.MethodGet, "/v1/sessions", nil)
	req.Host = "127.0.0.1:7757"
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1/sessions answered %d, not 200: %s", rec.Code, rec.Body)
	}
	var reply map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("/v1/sessions is not json: %s", rec.Body)
	}
	if _, ok := reply["sessions"]; !ok {
		t.Errorf("/v1/sessions answered without a session list: %s", rec.Body)
	}
}

// The schedule import route was removed with the Swift app it moved files
// from; asking for it is an unowned route, not a refused import.
func TestTheScheduleImportRouteIsGone(t *testing.T) {
	s := intSessNew(t)
	_, machine := intSessCredentials(t, s)
	req := httptest.NewRequest(http.MethodPost, "/v1/orchestrator/schedule-imports",
		strings.NewReader(`{"files":{"x.json":"{}"}}`))
	req.Host = "127.0.0.1:7757"
	req.Header.Set("X-Clawdline-Orchestrator", machine)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotImplemented || !strings.Contains(rec.Body.String(), "not_implemented") {
		t.Fatalf("the import route answered %d %s", rec.Code, rec.Body)
	}
}
