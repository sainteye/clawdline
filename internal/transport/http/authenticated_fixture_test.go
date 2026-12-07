package http

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/auth"
)

// authenticatedFixture is a core HTTP handler with its real gate.
type authenticatedFixture struct {
	t       *testing.T
	s       *Server
	h       http.Handler
	local   string
	machine string
	dir     string
}

func newAuthenticatedFixture(t *testing.T) *authenticatedFixture {
	t.Helper()
	p := waitingPane("%4", "")
	s, h, local, machine := wholeServer(t, touchPane{p}, touchPane{p})
	return &authenticatedFixture{t: t, s: s, h: h, local: local, machine: machine, dir: s.cfg.Dir}
}

// device pairs a reader or a sender. Senders inherit terminal access.
func (f *authenticatedFixture) device(name string, sender bool) (id, token string) {
	f.t.Helper()
	caps := auth.NewCaps(auth.Read)
	if sender {
		caps = auth.NewCaps(auth.Read, auth.Send)
	}
	id, token, err := f.s.gate().auth.AddDevice(name, caps, false)
	if err != nil {
		f.t.Fatal(err)
	}
	return id, token
}

func (f *authenticatedFixture) do(method, path, token, body string) *httptest.ResponseRecorder {
	headers := map[string]string{"Content-Type": "application/json"}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	return call{method: method, path: path, body: body, headers: headers}.do(f.h)
}
