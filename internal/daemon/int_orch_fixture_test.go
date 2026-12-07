package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
)

func intOrchServer(t testing.TB) *Server {
	t.Helper()
	return intOrchServerIn(t, t.TempDir())
}

func intOrchServerIn(t testing.TB, dir string) *Server {
	t.Helper()
	cfg := config.Config{Dir: dir, Host: "127.0.0.1", Port: 7757}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	st := s.Store()
	t.Cleanup(func() {
		_ = s.Close()
		_ = s.CloseTaskResources()
		_ = st.Close()
		daemonports.GateForConfig(cfg).Close()
	})
	return s
}

func intOrchTokens(t testing.TB, s *Server) (local, machine string) {
	t.Helper()
	local, machine, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	return local, machine
}

func intOrchRequest(method, path, body, local, machine, key string) *http.Request {
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if local != "" {
		req.Header.Set("Authorization", "Bearer "+local)
	}
	if machine != "" {
		req.Header.Set("X-Clawdline-Orchestrator", machine)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	return req
}

func intOrchServe(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func intOrchRefusal(rec *httptest.ResponseRecorder) string {
	var body struct {
		Error any `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	switch value := body.Error.(type) {
	case string:
		return value
	case map[string]any:
		code, _ := value["code"].(string)
		return code
	default:
		return ""
	}
}
