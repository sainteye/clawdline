package voicecopilot

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/auth"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type fixture struct {
	*Service
	handler                 http.Handler
	local, readOnly, sender string
}

func newFixture(t *testing.T, runtime Runtime) *fixture {
	t.Helper()
	dir := t.TempDir()
	s := New(Options{StateDir: dir})
	s.BindRuntime(runtime)
	handler, gate, err := httptransport.NewRouter(config.Config{Dir: dir, Port: 7757}, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	local, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	_, readOnly, err := gate.Authority().AddDeviceWithPermission("reader", true)
	if err != nil {
		t.Fatal(err)
	}
	_, sender, err := gate.Authority().AddDevice("sender", auth.NewCaps(auth.Read, auth.Send), false)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{Service: s, handler: handler, local: local, readOnly: readOnly, sender: sender}
}

func (f *fixture) call(method, path, body, token, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func voiceServer(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, Runtime{})
	st, err := store.Open(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f.BindRuntime(Runtime{Store: st})
	return f
}
