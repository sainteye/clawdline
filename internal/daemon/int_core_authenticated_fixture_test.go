package daemon

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
)

// intCoreAuthenticatedFixture is a core HTTP handler with its real gate.
type intCoreAuthenticatedFixture struct {
	t     *testing.T
	s     *Server
	h     http.Handler
	local string
}

func intCoreNewAuthenticatedFixture(t *testing.T) *intCoreAuthenticatedFixture {
	t.Helper()
	p := intSessWaitingPane("%4", "")
	s, h, local, _ := intSessWholeServer(t, intSessTouchPane{p}, intSessTouchPane{p})
	return &intCoreAuthenticatedFixture{t: t, s: s, h: h, local: local}
}

// device pairs a reader or a sender. Senders inherit terminal access.
func (f *intCoreAuthenticatedFixture) intCoreDevice(name string, sender bool) (id, token string) {
	f.t.Helper()
	caps := auth.NewCaps(auth.Read)
	if sender {
		caps = auth.NewCaps(auth.Read, auth.Send)
	}
	id, token, err := daemonports.GateForConfig(f.s.cfg).Authority().AddDevice(name, caps, false)
	if err != nil {
		f.t.Fatal(err)
	}
	return id, token
}

func (f *intCoreAuthenticatedFixture) do(method, path, token, body string) *httptest.ResponseRecorder {
	headers := map[string]string{"Content-Type": "application/json"}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	return intCoreCall{method: method, path: path, body: body, headers: headers}.do(f.h)
}

type intCoreCall struct {
	method, path, host, body string
	headers                  map[string]string
}

func (c intCoreCall) do(h http.Handler) *httptest.ResponseRecorder {
	method := c.method
	if method == "" {
		method = http.MethodPost
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+c.path, strings.NewReader(c.body))
	if c.body == "" {
		req.Body = http.NoBody
		req.ContentLength = 0
	}
	req.Host = "127.0.0.1:7757"
	if c.host != "" {
		req.Host = c.host
	}
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
