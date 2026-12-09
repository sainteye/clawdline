package orchestratorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func serve(t *testing.T, h http.Handler, method, path, token, body string, machine bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	req.Host = "127.0.0.1:7757"
	if machine {
		req.Header.Set("X-Clawdline-Orchestrator", token)
	} else if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// The moved coordination routes are served through the real gate without a
// Server: a write needs the orchestrator token, and a route that runs before
// the composition root binds a broker refuses instead of panicking.
func TestCoordinationRoutesNeedTheMachineTokenAndABoundBroker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	h, g, err := daemonports.NewRouter(config.Config{Dir: dir, Port: 7757}, New(Runtime{}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	local, err := g.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	machine, err := g.MachineToken()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/orchestrator/waits", "/v1/orchestrator/completions", "/v1/orchestrator/detached-tasks"} {
		if rec := serve(t, h, http.MethodPost, path, local, `{}`, false); rec.Code != http.StatusForbidden {
			t.Fatalf("POST %s with the local token = %d %s, want 403", path, rec.Code, rec.Body)
		}
		rec := serve(t, h, http.MethodPost, path, machine, `{}`, true)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "store_unavailable") {
			t.Fatalf("POST %s without a broker = %d %s, want 503 store_unavailable", path, rec.Code, rec.Body)
		}
	}
}

func TestStaticRoutesNameEveryMovedPattern(t *testing.T) {
	got := map[string]bool{}
	for _, r := range StaticRoutes() {
		got[r.Pattern] = true
	}
	for _, p := range []string{"/v1/orchestrator/waits", "/v1/orchestrator/waits/", "/v1/orchestrator/completions", "/v1/orchestrator/completions/",
		"/v1/orchestrator/detached-tasks"} {
		if !got[p] {
			t.Fatalf("StaticRoutes lacks %s", p)
		}
	}
}

func TestDashboardReadsCoordinatorAndObligationsWithTheLocalToken(t *testing.T) {
	broker := moduleBroker(t)
	svc := New(Runtime{
		Broker:   broker,
		Store:    broker.Ledger.Store.Events.(*store.Store),
		StateDir: broker.Ledger.Dir,
		Reading: func(context.Context) session.Inventory {
			return session.Inventory{Complete: true}
		},
	})
	handler, local, machine := moduleRouter(t, broker.Ledger.Dir, svc)
	const coordinatorPath = "/v1/next/coordinator"
	res := serve(t, handler, http.MethodGet, coordinatorPath, local, "", false)
	var coordinator contract.CoordinatorSnapshot
	if err := json.Unmarshal(res.Body.Bytes(), &coordinator); err != nil || res.Code != http.StatusOK ||
		coordinator.Registered || coordinator.Record != nil || coordinator.Liveness != contract.LivenessOffline {
		t.Fatalf("coordinator: %d %s (%v)", res.Code, res.Body, err)
	}
	if rec := serve(t, handler, http.MethodPost, coordinatorPath, local, "{}", false); rec.Code != http.StatusForbidden {
		t.Fatalf("local write: %d %s", rec.Code, rec.Body)
	}
	if rec := serve(t, handler, http.MethodPost, coordinatorPath, machine, "{}", true); rec.Code != http.StatusMethodNotAllowed ||
		!strings.Contains(rec.Body.String(), "route_moved") {
		t.Fatalf("machine write: %d %s", rec.Code, rec.Body)
	}
	res = serve(t, handler, http.MethodGet, "/v1/next/obligations", local, "", false)
	var obligations contract.ObligationList
	if err := json.Unmarshal(res.Body.Bytes(), &obligations); err != nil || res.Code != http.StatusOK ||
		obligations.Obligations == nil || len(obligations.Obligations) != 0 || obligations.Stuck != 0 {
		t.Fatalf("obligations: %d %s (%v)", res.Code, res.Body, err)
	}
}

func moduleRouter(t *testing.T, dir string, svc *Service) (http.Handler, string, string) {
	t.Helper()
	handler, gate, err := daemonports.NewRouter(config.Config{Dir: dir, Port: 7757}, svc)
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
	return handler, local, machine
}

func moduleBroker(t *testing.T) *orchestrator.Broker {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(dir)},
			Dir:       dir,
		},
	})
}
