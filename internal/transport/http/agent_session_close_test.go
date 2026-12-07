package http

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func agentCloseCode(t *testing.T, s *Server, method, path, body string) (int, string, []byte) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.workV2Route(rec, agentWorkV2Request(method, path, body, ""))
	var refusal struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &refusal)
	return rec.Code, refusal.Error, rec.Body.Bytes()
}

// Every refused request leaves a daemon log line with its code, so a
// permission rule can be checked afterwards, even through a wrapping writer.
func TestARefusalIsLoggedWithItsCode(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	rec := httptest.NewRecorder()
	cw := &countingWriter{ResponseWriter: rec, stats: &routeStats{}}
	writeRefusal(wrappedWriter{cw}, http.StatusConflict, "close_blocked", "This Session still has unfinished work.")
	logRefusal(httptest.NewRequest(http.MethodPost, "/x", nil), "POST /x", "local", cw.statusOr(), cw.refusal)
	logRefusal(httptest.NewRequest(http.MethodGet, "/y", nil), "GET /y", "device", http.StatusForbidden, "")
	logRefusal(httptest.NewRequest(http.MethodGet, "/z", nil), "GET /z", "local", http.StatusOK, "")
	got := buf.String()
	for _, want := range []string{"refusal: 409 close_blocked POST /x caller=local", "refusal: 403 - GET /y caller=device"} {
		if !strings.Contains(got, want) {
			t.Errorf("log lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "/z") {
		t.Errorf("an answered request was logged as a refusal:\n%s", got)
	}
}

type wrappedWriter struct{ http.ResponseWriter }

func (w wrappedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
