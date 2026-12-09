package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/cloudvocab"
	"github.com/sainteye/clawdline/internal/domain/session"
)

const (
	actorHeader = cloudvocab.ActorHeader
	actorDevice = cloudvocab.ActorDevice
)

type browserFixture struct {
	h                          http.Handler
	local, send, read, machine string
}

func newBrowserFixture(t *testing.T, s *Service) *browserFixture {
	t.Helper()
	h, gate, err := daemonports.NewRouter(s.cfg, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	local, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	machine, err := gate.MachineToken()
	if err != nil {
		t.Fatal(err)
	}
	_, send, err := gate.Authority().AddDeviceWithPermission("sender", false)
	if err != nil {
		t.Fatal(err)
	}
	_, read, err := gate.Authority().AddDeviceWithPermission("reader", true)
	if err != nil {
		t.Fatal(err)
	}
	return &browserFixture{h: h, local: local, send: send, read: read, machine: machine}
}

func browserTestBroker(t *testing.T, dir string, live ...session.Session) *orchestrator.Broker {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
			Dir:       dir,
		},
		Host: brokerstate.SessionHost{
			Live: func(context.Context) []session.Session { return live },
		},
	})
}

func newTestBrowser(t *testing.T) *Service {
	t.Helper()
	return New(config.Config{Dir: t.TempDir(), Port: 7757})
}

type call struct {
	method, path, body string
	headers            map[string]string
}

func (c call) do(h http.Handler) *httptest.ResponseRecorder {
	r := httptest.NewRequest(c.method, "http://127.0.0.1:7757"+c.path, strings.NewReader(c.body))
	r.Header.Set("Content-Type", "application/json")
	for name, value := range c.headers {
		r.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func (f *browserFixture) person(method, path, body, token string) *http.Request {
	r := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set(actorHeader, actorDevice)
	}
	return r
}

func (f *browserFixture) agent(method, path, body string) *http.Request {
	r := f.person(method, path, body, "")
	r.Header.Set("X-Clawdline-Orchestrator", f.machine)
	return r
}

func (f *browserFixture) serve(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func codeOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var refusal struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &refusal); err != nil {
		t.Fatal(err)
	}
	if refusal.Code != "" {
		return refusal.Code
	}
	return refusal.Error
}

func mustBrowserPolicy(t *testing.T, s *Service) nextconfig.BrowserPolicy {
	t.Helper()
	p, err := s.Policy()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func browserOK(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", w.Code, w.Body)
	}
}
