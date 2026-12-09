package workv2

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	workwire "github.com/sainteye/clawdline/internal/transport/http/workv2"
)

type testRoutes []httptransport.RouteSpec

func (r testRoutes) Routes() []httptransport.RouteSpec { return r }

func testRoute(pattern string, policy httptransport.RoutePolicy, handler http.HandlerFunc) httptransport.RouteSpec {
	return httptransport.RouteSpec{
		Route:  httptransport.Route{Method: "*", Pattern: pattern},
		Handle: handler,
		Policy: policy,
	}
}

type workFixture struct {
	handler        http.Handler
	local, machine string
}

func newWorkFixture(t *testing.T, dir string, service *Service, extra ...httptransport.RouteSpec) workFixture {
	t.Helper()
	handler, gate, err := daemonports.NewRouter(config.Config{Dir: dir, Port: 7757}, service, testRoutes(extra))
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
	return workFixture{handler: handler, local: local, machine: machine}
}

func (f workFixture) person(method, path, body, key string) *http.Request {
	r := newRequest(method, path, body, key)
	r.Header.Set("Authorization", "Bearer "+f.local)
	return r
}

func (f workFixture) agent(method, path, body, key string) *http.Request {
	r := newRequest(method, path, body, key)
	r.Header.Set("X-Clawdline-Orchestrator", f.machine)
	return r
}

func newRequest(method, path, body, key string) *http.Request {
	r := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	return r
}

func (f workFixture) serve(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

func codeOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	if code := httptransport.ExtractRefusalCode(w.Body.Bytes()); code != "" {
		return code
	}
	t.Fatalf("expected a refusal code: %d %s", w.Code, w.Body)
	return ""
}

// routeFixture gives the module a durable store and one controllable Session.
// Requests use the same admission policies as the daemon.
type routeFixture struct {
	*Service
	workFixture
	broker  *orchestrator.Broker
	store   *store.Store
	runs    app.Runs
	project string
}

type workPane struct {
	ports.TerminalHost
	s    session.Session
	sent []string
}

func (p *workPane) Name() string { return string(p.s.Backend) }

func (p *workPane) Inventory(context.Context) (session.Inventory, error) {
	return session.Inventory{Complete: true, Sessions: []session.Session{p.s}}, nil
}

func (p *workPane) Send(_ context.Context, _ session.Session, text string) error {
	p.sent = append(p.sent, text)
	return nil
}

func newRouteFixture(t *testing.T, state session.State) (*routeFixture, *workPane) {
	t.Helper()
	dir := t.TempDir()
	projectDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := projects.PlaceID(projectDir)
	p := &workPane{s: session.Session{ID: "pane-4", CWD: projectDir, Backend: session.BackendTmux,
		Assistant: session.AssistantClaude, State: state, ConversationID: "10000000-0000-4000-8000-000000000004"}}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	runs := app.Runs{Store: st}
	reading := func(ctx context.Context) session.Inventory {
		inv, _ := p.Inventory(ctx)
		return inv
	}
	hosts := []ports.TerminalHost{p}
	b := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(dir)},
			Dir:       dir,
		},
		Host: brokerstate.SessionHost{
			Language: "en",
			Live:     func(ctx context.Context) []session.Session { return reading(ctx).Sessions },
		},
	})
	s := New(dir)
	s.BindRuntime(Runtime{Store: st, Broker: daemonports.NewWorkBroker(b), Reading: reading, FreshReading: reading, LiveProjectSessions: reading,
		Receipted: daemonports.ReceiptedOver(st.Tasks.Receipts), RunIntent: func(run func()) bool { run(); return true },
		ProjectCatalog: func(session.Inventory) map[string]workwire.ProjectWire {
			return map[string]workwire.ProjectWire{project: {ID: project, Label: filepath.Base(projectDir), Path: projectDir, Available: true}}
		},
		FindProject: func(_ context.Context, id string) (workwire.ProjectWire, bool) {
			return workwire.ProjectWire{ID: project, Path: projectDir}, id == project
		},
		IssueSyncTarget: func(http.ResponseWriter, *http.Request, string, *workwire.IssueSyncRequest) (*work.IssueTarget, bool) {
			return nil, true
		},
		Actions: func() app.Actions { return app.Actions{Inventory: app.Inventory{Terminals: hosts}, Terminals: hosts} },
		RelayRun: func(ctx context.Context, id string) (*work.Run, error) {
			run, err := runs.Relay(ctx, id)
			return &run, err
		},
	})
	return &routeFixture{Service: s, workFixture: newWorkFixture(t, dir, s), store: st, broker: b, runs: runs, project: project}, p
}

func newAssignedRouteFixture(t *testing.T, state session.State) (*routeFixture, *workPane, app.WorkV2View) {
	t.Helper()
	f, pane := newRouteFixture(t, state)
	f.WorkSystem().GateSettings = func(context.Context) (app.WorkV2GateSettings, error) {
		return app.WorkV2GateSettings{}, nil
	}
	item, err := f.WorkSystem().Create(t.Context(), app.NewWorkV2{ProjectID: f.project, ProjectPath: pane.s.CWD,
		Kind: work.KindFeature, Title: "Queued assignment", Description: "Wait for the current turn to finish.",
		AcceptanceCriteria: "The assignment reaches its intended Session.", Actor: "local"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return f, pane, item
}

func issueFixtureRun(t *testing.T, f *routeFixture, p *workPane, text string) string {
	t.Helper()
	run, err := f.runs.Issue(t.Context(), p.s, "local", text)
	if err != nil {
		t.Fatal(err)
	}
	return run.ID
}

func fixtureSessionItem(t *testing.T, conversation, run, project, kind string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"session_id": conversation, "via": map[string]string{"run": run},
		"project_id": project, "kind": kind, "title": "Tidy the release notes", "description": "The person asked for this.",
		"acceptance_criteria": "The release notes are ready to publish."})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
