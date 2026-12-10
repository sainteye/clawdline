package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/orchestratorhttp"
	"github.com/sainteye/clawdline/internal/daemon/projectsops"
	"github.com/sainteye/clawdline/internal/daemon/sessionfeatures"
	"github.com/sainteye/clawdline/internal/daemon/sessions"
	"github.com/sainteye/clawdline/internal/daemon/squadhttp"
	"github.com/sainteye/clawdline/internal/daemon/workv2"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	workwire "github.com/sainteye/clawdline/internal/transport/http/workv2"
)

type (
	intWorkItemWire  = workwire.ItemWire
	intWorkEventWire = workwire.EventWire
	intWorkStepWire  = workwire.StepWire
	intWorkTodoWire  = workwire.DirectTodoWire
)

type intWorkFixture struct {
	*Server
	intWorkService                   *workv2.Service
	intWorkFeatures                  *sessionfeatures.Service
	intWorkSessions                  *sessions.Service
	intWorkProjects                  *projectsops.Service
	intWorkHTTP                      http.Handler
	intWorkPersonToken               string
	intWorkLocalToken                string
	intWorkMachineToken              string
	intWorkPersonID                  string
	intWorkReplaceMachineItemReceipt func(context.Context, receipt.Key, receipt.Answer) error
}

// intWorkNewFixture assembles the Board and the daemon modules it calls, with
// a temporary state directory and no native terminal discovery or scheduler.
func intWorkNewFixture(t *testing.T, dir string, pane *intWorkPane) *intWorkFixture {
	t.Helper()
	cfg := config.Config{Dir: dir, Host: "127.0.0.1"}
	work := workv2.New(dir)
	sess := sessions.New(sessions.Options{StateDir: dir})
	features := sessionfeatures.New(sessionfeatures.Options{StateDir: dir})
	orch := orchestratorhttp.New(orchestratorhttp.Runtime{})
	prj, err := projectsops.New(projectsops.Options{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := newAssembly(cfg, &featureBindings{
		work: work.TransportHooks(), sessions: sess, sessionFeatures: features.Hooks(),
		orchestrator: orch.TransportHooks(), projectsOps: prj,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.Server = daemonports.NewHTTPServer(cfg,
		httptransport.WithRouteModule(work),
		httptransport.WithRouteModule(orch),
		httptransport.WithRouteModule(sess),
		httptransport.WithCloseHook("sessions", sess.Close),
		httptransport.WithRouteModule(features),
	)
	if pane != nil {
		srv.ConfigureInventory(app.Inventory{Terminals: []ports.TerminalHost{pane}, Screen: pane})
	}
	BindSquadRuntime(srv, &squadhttp.Core{Store: Store(srv), PlaceList: func(ctx context.Context) []projects.Place {
		return ListedPlaces(srv, ctx)
	}})
	broker := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(Store(srv)),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(dir)},
			Dir:       dir,
		},
		Host: brokerstate.SessionHost{
			Settings:  orchestratorhttp.SettingsPort{StateDir: dir},
			Processes: orchestratorhttp.ProcessPort{},
		},
	})
	SetOrchestratorBroker(srv, broker)
	orch.BindRuntime(orchestratorhttp.Runtime{
		OrchestratorHostPorts: OrchestratorHostPorts(srv),
		Broker:                broker, Store: Store(srv), StateDir: dir, Runs: OrchestratorRuns(srv),
		Reading: srv.Reading, FreshReading: srv.FreshReading, SessionSubroute: func(w http.ResponseWriter, r *http.Request, id string, action string) {
			ServeOrchestratorSessionSubroute(srv, w, r, id, action)
		},
	})
	prj.BindRuntime(ProjectsOpsRuntime(srv))
	sess.BindRuntime(SessionRuntimeFor(srv))
	features.BindRuntime(SessionFeaturesRuntimeFor(srv))

	gate := daemonports.GateForConfig(cfg)
	t.Cleanup(gate.Close)
	local, machine, err := srv.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	personID, personToken, err := gate.Authority().AddDeviceWithPermission("Test phone", false)
	if err != nil {
		t.Fatal(err)
	}
	fixture := &intWorkFixture{
		Server: srv, intWorkService: work, intWorkFeatures: features, intWorkSessions: sess, intWorkProjects: prj,
		intWorkLocalToken: local, intWorkMachineToken: machine,
		intWorkPersonID: personID, intWorkPersonToken: personToken,
		intWorkReplaceMachineItemReceipt: Store(srv).Tasks.Receipts.ReplaceReceipt,
	}
	rt := WorkRuntime(srv)
	rt.Thumbnails = sess.ArtifactThumbnails()
	rt.ReplaceMachineItemReceipt = func(ctx context.Context, key receipt.Key, answer receipt.Answer) error {
		return fixture.intWorkReplaceMachineItemReceipt(ctx, key, answer)
	}
	work.BindRuntime(rt)
	fixture.intWorkHTTP = srv.Handler()
	return fixture
}

func intWorkPaneServer(t *testing.T, pane *intWorkPane) *intWorkFixture {
	t.Helper()
	return intWorkNewFixture(t, filepath.Join(t.TempDir(), "clawdline-next"), pane)
}

func (s *intWorkFixture) intWorkServe(w http.ResponseWriter, r *http.Request) {
	if r.Host == "example.com" {
		r.Host = "127.0.0.1"
	}
	if r.Header.Get("X-Clawdline-Orchestrator") == "" && r.Header.Get("Authorization") == "" {
		r.Header.Set("Authorization", "Bearer "+s.intWorkPersonToken)
	}
	if r.Header.Get("Content-Type") == "" {
		r.Header.Set("Content-Type", "application/json")
	}
	s.intWorkHTTP.ServeHTTP(w, r)
}

func (s *intWorkFixture) intWorkAuthorizeMachine(r *http.Request) {
	r.Header.Set("X-Clawdline-Orchestrator", s.intWorkMachineToken)
}

func (s *intWorkFixture) intWorkAuthorizeLocal(r *http.Request) {
	r.Header.Set("Authorization", "Bearer "+s.intWorkLocalToken)
}

func (s *intWorkFixture) intWorkAssign(ctx context.Context, id, actor string, version int64,
	mode, terminal, assistant, model string, file app.WorkV2Filer) (app.WorkV2View, error) {
	return s.intWorkService.Assign(ctx, id, actor, "", version, mode, terminal, assistant, model, "", file)
}

func (s *intWorkFixture) intWorkUseInventory(read func(context.Context) session.Inventory) {
	rt := ProjectsOpsRuntime(s.Server)
	rt.ReadInventory = read
	s.intWorkProjects.BindRuntime(rt)
}

func intWorkCodeOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode refusal: %v: %s", err, rec.Body)
	}
	return body.Error
}

func intWorkSetFixtureProjectPlaces(t *testing.T, paths ...string) {
	t.Helper()
	data, err := json.Marshal(paths)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "places.json")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(projects.FixtureEnv, file)
}

// intWorkPane is a terminal host with one live Session and a record of deliveries.
type intWorkPane struct {
	mu   sync.Mutex
	s    session.Session
	acts []string
}

func (*intWorkPane) Name() string { return "tmux" }
func (p *intWorkPane) Inventory(context.Context) (session.Inventory, error) {
	return session.Inventory{Complete: true, Sessions: []session.Session{p.s}}, nil
}
func (*intWorkPane) Open(context.Context, ports.OpenRequest) (session.Session, error) {
	return session.Session{}, errors.New("no terminal launch")
}
func (p *intWorkPane) Send(_ context.Context, _ session.Session, text string) error {
	p.intWorkAct("send:" + text)
	return nil
}
func (*intWorkPane) Interrupt(context.Context, session.Session) error            { return nil }
func (*intWorkPane) Close(context.Context, session.Session) error                { return nil }
func (*intWorkPane) Type(context.Context, session.Session, string) error         { return nil }
func (*intWorkPane) Reveal(context.Context, session.Session, bool) error         { return nil }
func (*intWorkPane) Screen(context.Context, session.Session, int) (string, bool) { return "", false }
func (*intWorkPane) Capture(context.Context, session.Session) (string, bool) {
	return "", false
}
func (p *intWorkPane) intWorkAct(action string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.acts = append(p.acts, action)
}
func (p *intWorkPane) intWorkDone() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.acts...)
}

func intWorkNewProject(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "notes")
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	project, ok := projects.CanonicalProjectKey(dir)
	if !ok {
		t.Fatalf("no canonical Project for %s", dir)
	}
	intWorkSetFixtureProjectPlaces(t, project)
	return project
}

func (s *intWorkFixture) replaceBroker(next *orchestrator.Broker) {
	*s.broker = *next
	if s.intWorkFeatures != nil {
		s.intWorkFeatures.BindRuntime(SessionFeaturesRuntimeFor(s.Server))
	}
	rt := WorkRuntime(s.Server)
	rt.Thumbnails = s.intWorkSessions.ArtifactThumbnails()
	rt.ReplaceMachineItemReceipt = func(ctx context.Context, key receipt.Key, answer receipt.Answer) error {
		return s.intWorkReplaceMachineItemReceipt(ctx, key, answer)
	}
	s.intWorkService.BindRuntime(rt)
}
