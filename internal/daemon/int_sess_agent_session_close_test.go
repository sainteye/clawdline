package daemon

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func intSessAgentCloseCode(t *testing.T, s *Server, method, path, body string) (int, string, []byte) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.intSessWorkRoute(rec, intSessRequest(method, path, body, ""))
	return rec.Code, intSessCodeOf(t, rec), rec.Body.Bytes()
}

// Every refused request leaves a daemon log line with its code, so a
// permission rule can be checked afterwards, even through a wrapping writer.

func TestIntSessARefusalIsLoggedWithItsCode(t *testing.T) {
	s := intSessNew(t)
	_, reader := intSessDevice(t, s, "reader", false)
	httptransport.WithRoutes(
		httptransport.RouteSpec{Route: httptransport.Route{Method: "POST", Pattern: "/v1/test/close"}, Handle: func(w http.ResponseWriter, _ *http.Request) {
			httptransport.WriteRefusal(intSessWrappedWriter{w}, http.StatusConflict, "close_blocked", "This Session still has unfinished work.")
		}, Policy: httptransport.PolicyDeviceDefault},
		httptransport.RouteSpec{Route: httptransport.Route{Method: "GET", Pattern: "/v1/test/forbidden"}, Handle: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		}, Policy: httptransport.PolicyDeviceDefault},
	)(s.Server)

	var buf bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(previous) })
	s.intSessReadRoute(httptest.NewRecorder(), intSessRequest(http.MethodPost, "/v1/test/close", "{}", ""))
	req := intSessRequest(http.MethodGet, "/v1/test/forbidden", "", "")
	req.Header.Set("Authorization", "Bearer "+reader)
	s.Handler().ServeHTTP(httptest.NewRecorder(), req)
	s.intSessReadRoute(httptest.NewRecorder(), intSessRequest(http.MethodGet, "/v1/health", "", ""))
	got := buf.String()
	for _, want := range []string{"refusal: 409 close_blocked POST /v1/test/close caller=local", "refusal: 403 - GET /v1/test/forbidden caller=device"} {
		if !strings.Contains(got, want) {
			t.Errorf("log lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "/v1/health") {
		t.Errorf("an answered request was logged as a refusal:\n%s", got)
	}
}

type intSessWrappedWriter struct{ http.ResponseWriter }

func (w intSessWrappedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
