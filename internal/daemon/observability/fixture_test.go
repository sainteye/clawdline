package observability

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const machineHeader = "X-Clawdline-Orchestrator"

// gateFixture is the observability routes behind the real gate and route
// policy table, with every kind of caller's credential. The Service behind
// the routes can be swapped with use, so a test can rebuild it on the same
// state directory and gate.
type gateFixture struct {
	t                          *testing.T
	dir                        string
	h                          http.Handler
	svc                        *Service
	gate                       *httptransport.GateHandle
	local, send, read, machine string
}

func newGateFixture(t *testing.T) *gateFixture {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "next")
	f := &gateFixture{t: t, dir: dir, svc: New(dir)}
	h, gate, err := daemonports.NewRouter(config.Config{Dir: dir, Port: 7757}, fixtureModule{f})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	f.h, f.gate = h, gate
	if f.local, err = gate.LocalToken(); err != nil {
		t.Fatal(err)
	}
	if _, f.send, err = gate.Authority().AddDevice("sender", auth.NewCaps(auth.Read, auth.Send), false); err != nil {
		t.Fatal(err)
	}
	if _, f.read, err = gate.Authority().AddDevice("reader", auth.NewCaps(auth.Read), false); err != nil {
		t.Fatal(err)
	}
	if f.machine, err = gate.MachineToken(); err != nil {
		t.Fatal(err)
	}
	return f
}

// use puts s behind the fixture's routes and returns the gated handler.
func (f *gateFixture) use(s *Service) http.Handler {
	f.svc = s
	return f.h
}

// device pairs another device and returns its id and token.
func (f *gateFixture) device(name string, sender bool) (id, token string) {
	f.t.Helper()
	caps := auth.NewCaps(auth.Read)
	if sender {
		caps = auth.NewCaps(auth.Read, auth.Send)
	}
	id, token, err := f.gate.Authority().AddDevice(name, caps, false)
	if err != nil {
		f.t.Fatal(err)
	}
	return id, token
}

func (f *gateFixture) do(method, path, token, body string) *httptest.ResponseRecorder {
	headers := map[string]string{"Content-Type": "application/json"}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	return call{method: method, path: path, body: body, headers: headers}.do(f.h)
}

// fixtureModule mounts the Service's own route table, policies included,
// and dispatches each request to whichever Service the fixture holds now.
type fixtureModule struct{ f *gateFixture }

func (m fixtureModule) Routes() []httptransport.RouteSpec {
	specs := New("").Routes()
	for i := range specs {
		pattern := specs[i].Route.Pattern
		specs[i].Handle = func(w http.ResponseWriter, r *http.Request) {
			for _, sp := range m.f.svc.Routes() {
				if sp.Route.Pattern == pattern {
					sp.Handle(w, r)
					return
				}
			}
			http.NotFound(w, r)
		}
	}
	return specs
}

type call struct {
	method, path, body string
	headers            map[string]string
}

func (c call) do(h http.Handler) *httptest.ResponseRecorder {
	method := c.method
	if method == "" {
		method = http.MethodPost
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+c.path, strings.NewReader(c.body))
	req.Host = "127.0.0.1:7757"
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func refusalCode(rec *httptest.ResponseRecorder) string {
	var r struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	return r.Error.Code
}
