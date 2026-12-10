package projectassistants

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/memory"
	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	projectadapter "github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	core "github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	apppa "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/browser"
	"github.com/sainteye/clawdline/internal/daemon/configops"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/observability"
	"github.com/sainteye/clawdline/internal/daemon/orchestratorhttp"
	"github.com/sainteye/clawdline/internal/daemon/projectsops"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const (
	machineHeader = "X-Clawdline-Orchestrator"
	actorHeader   = "X-Clawdline-Actor"
	actorDevice   = "device"
	sessionCookie = "clawdline-next"
)

type testService struct {
	*runtimeState
	hostRuntime
	networkHTTP
	botHTTP
	charterHTTP
	capacityHTTP
	rawBroker     *orchestrator.Broker
	coreBroker    *orchestrator.Broker
	startCapacity func(context.Context)
	*Service
	t        *testing.T
	modules  []httptransport.RouteModule
	coreOnce sync.Once
	core     http.Handler
}

func newTestService(t *testing.T, cfg config.Config) (*testService, error) {
	t.Helper()
	st, err := store.Open(cfg.Dir)
	if err != nil {
		return nil, err
	}
	icons, err := icon.NewRegistryWithOverrides(cfg.Dir)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	s := New(cfg)
	broker := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projectadapter.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(cfg.Dir), Git: git.New()},
		},
	})
	s.BindRuntime(Runtime{
		Store: st, Broker: testProjectAssistantsBroker(broker), Icons: icons, Memory: memory.New(cfg.Dir),
		Thumbs: artifacts.NewThumbnailCache(int(httptransport.CapacityLimit(capacity.CacheImageThumbs))),
	})
	state := s.runtimeState
	return &testService{rawBroker: broker, Service: s, runtimeState: state, hostRuntime: hostRuntime{state}, networkHTTP: networkHTTP{state}, botHTTP: botHTTP{state}, charterHTTP: charterHTTP{state}, capacityHTTP: capacityHTTP{state}, t: t}, nil
}

func (s *testService) router(modules ...httptransport.RouteModule) http.Handler {
	s.t.Helper()
	h, gate, err := daemonports.NewRouter(s.cfg, modules...)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(gate.Close)
	return h
}

func (s *testService) Handler() http.Handler {
	h := s.router(append([]httptransport.RouteModule{s.Service}, s.modules...)...)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch path {
		case "/v1/settings", "/v1/auth/devices/browser", "/v1/projects", "/v1/places", "/v1/capacity", "/v1/diagnostics", "/v1/orchestrator/callbacks":
			s.coreHandler().ServeHTTP(w, r)
		default:
			h.ServeHTTP(w, r)
		}
	})
}

// The cross-surface tests exercise existing Settings, Places and device
// provisioning on their own router. All Bot routes go through NewRouter.
func (s *testService) coreHandler() http.Handler {
	s.coreOnce.Do(func() {
		projects, err := projectsops.New(projectsops.Options{StateDir: s.cfg.Dir, Icons: s.Icons})
		if err != nil {
			s.t.Fatal(err)
		}
		settings := configops.New(configops.Options{StateDir: s.cfg.Dir})
		coordination := orchestratorhttp.New(orchestratorhttp.Runtime{})
		observe := observability.New(s.cfg.Dir)
		observe.WithCapacityArea("projectassistant", s.CapacityMeasures)
		core := daemonports.NewHTTPServer(s.cfg,
			httptransport.WithRouteModule(projects),
			httptransport.WithRouteModule(settings),
			httptransport.WithRouteModule(coordination),
			httptransport.WithRouteModule(observe),
		)

		s.coreBroker = coordination.NewBroker(s.Store, s.cfg.Dir, s.cfg.Port, func(b *orchestrator.Broker) {
			b.Bots.BotHost = botsvc.BotLifecycleHostFuncs[brokerstate.Record]{OnBotAgent: s.BrokerBotAgent, OnBotCallbackAgent: s.BrokerBotCallbackAgent}
			b.Bots.CallbackDaemonEnv = func() map[string]string { return daemonports.CallbackDaemonEnv(s.cfg) }
		})
		s.t.Cleanup(func() { _ = s.coreBroker.ResourceService().Close() })
		coordination.BindRuntime(orchestratorhttp.Runtime{Broker: s.coreBroker, Store: s.Store, StateDir: s.cfg.Dir})
		settings.BindRuntime(configops.Runtime{Store: s.Store, SetMachineSettings: s.SetProjectAssistantSettings})
		projects.BindRuntime(daemonports.ProjectsOpsRuntime{Store: s.Store})
		observe.BindRuntime(observability.Runtime{Store: func() *store.Store { return s.Store }})
		observe.Capacity().BindRuntime(daemonports.ObservabilityCapacityRuntime{Diagnostics: core.PopulateDiagnostics})
		s.RecentPlaces = func(context.Context) []projectadapter.Place { return projects.ListProjectPlaces(nil, 40) }
		s.startCapacity = observe.Capacity().StartCapacity
		s.CountCloudHook = core.CountCloudRoutineHook
		s.core = core.Handler()
	})
	return s.core
}

func (s *testService) CloudCredentials() (local, machine string, err error) {
	gate := s.gate()
	if local, err = gate.LocalToken(); err != nil {
		return "", "", err
	}
	machine, err = gate.MachineToken()
	return
}

func (s *testService) mountBrowser() {
	b := browser.New(s.cfg)
	b.BindRuntime(browser.Runtime{Broker: s.rawBroker, Store: s.Store, BotTarget: s.ResolveBrowserBotTarget, OwnerBot: s.BrowserOwnerBot})
	s.Browser = b
	s.modules = append(s.modules, b)
}

func (f *paServerFixture) mountBrowser() {
	f.s.mountBrowser()
	f.h = f.s.Handler()
}

type routes []httptransport.RouteSpec

func (r routes) Routes() []httptransport.RouteSpec { return r }

type call struct {
	method, path, body string
	headers            map[string]string
}

func (c call) do(handler http.Handler) *httptest.ResponseRecorder {
	r := httptest.NewRequest(c.method, "http://127.0.0.1"+c.path, strings.NewReader(c.body))
	for name, value := range c.headers {
		r.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

type pane struct {
	mu sync.Mutex
	s  session.Session
}

func paneService(t *testing.T, p *pane) *testService {
	t.Helper()
	s, err := newTestService(t, config.Config{Dir: t.TempDir(), Port: 7757})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Store.Close() })
	s.rawBroker.Host.Live = func(context.Context) []session.Session {
		p.mu.Lock()
		defer p.mu.Unlock()
		return []session.Session{p.s}
	}
	return s
}

func entry(t *testing.T, d contract.CapacityDiagnostics, name string) contract.CapacityEntry {
	t.Helper()
	for _, row := range d.Entries {
		if row.Name == name {
			return row
		}
	}
	t.Fatalf("capacity entry %s is missing", name)
	return contract.CapacityEntry{}
}

func (s *testService) workV2() *core.WorkSystemV2 {
	return core.NewWorkSystemV2WithRepository(daemonports.NewWorkV2Repository(s.Store))
}

func codeOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error any `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	switch e := body.Error.(type) {
	case string:
		return e
	case map[string]any:
		code, _ := e["code"].(string)
		return code
	}
	return ""
}

func (s *testService) setBroker(b *orchestrator.Broker) {
	s.rawBroker = b
	s.Broker = testProjectAssistantsBroker(b)
}

func testProjectAssistantsBroker(b *orchestrator.Broker) *BrokerPort {
	if b == nil {
		return nil
	}
	workPort := &apppa.WorkBrokerPort{
		Ledger:       b.Ledger,
		Coordination: b.Coordination,
		Bots:         b.Bots,
		Actions:      b,
		Events: func() brokerstate.BrokerEventRepository {
			if b.Ledger == nil || b.Ledger.Store == nil {
				return nil
			}
			return b.Ledger.Store.Events
		},
	}
	hostPort := &projectassistanthost.BrokerPort{
		Work: workPort,
		Bots: b.Bots,
		Outbox: func() brokerstate.BrokerOutboxRepository {
			if b.Ledger == nil || b.Ledger.Store == nil {
				return nil
			}
			return b.Ledger.Store.Outbox
		},
		HasStore: func() bool {
			return b.Ledger != nil && b.Ledger.Store != nil
		},
	}
	return &BrokerPort{
		Host: hostPort,
		MessageSourceLabel: func(sender session.Session) string {
			if b.Host == nil || b.Host.Sessions == nil {
				return ""
			}
			return b.Host.Sessions.MessageSourceLabel(sender)
		},
		ReportViewing: b.Bots.ReportViewing,
		RunRecorded:   b.RunRecorded,
	}
}
