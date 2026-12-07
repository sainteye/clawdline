package projectassistants

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/memory"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	core "github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/browser"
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
	botHTTP
	charterHTTP
	capacityHTTP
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
	broker := &orchestrator.Broker{
		Store: st, Tasks: taskdir.New(cfg.Dir), Git: git.New(),
	}
	s.BindRuntime(Runtime{
		Store: st, Broker: broker, Icons: icons, Memory: memory.New(cfg.Dir),
		Thumbs: artifacts.NewThumbnailCache(int(httptransport.CapacityLimit(capacity.CacheImageThumbs))),
	})
	state := s.runtimeState
	return &testService{Service: s, runtimeState: state, botHTTP: botHTTP{state}, charterHTTP: charterHTTP{state}, capacityHTTP: capacityHTTP{state}, t: t}, nil
}

func (s *testService) router(modules ...httptransport.RouteModule) http.Handler {
	s.t.Helper()
	h, gate, err := httptransport.NewRouter(s.cfg, modules...)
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
		options := []httptransport.Option{
			httptransport.WithProjectAssistantRuntime(s.Service),
			httptransport.WithCapacityArea("projectassistant", s.CapacityMeasures),
			httptransport.WithBrowserService(s.Browser),
		}
		core, err := httptransport.New(s.cfg, options...)
		if err != nil {
			s.t.Error(err)
			s.core = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "core fixture failed", http.StatusInternalServerError)
			})
			return
		}
		s.t.Cleanup(func() {
			_ = core.CloseTaskResources()
			_ = core.Store().Close()
		})
		s.RecentPlaces = core.RecentProjectPlaces
		s.startCapacity = core.StartCapacity
		s.coreBroker = core.BrowserBroker()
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
	b.BindRuntime(browser.Runtime{Broker: s.broker, BotTarget: s.ResolveBrowserBotTarget, OwnerBot: s.BrowserOwnerBot})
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
	t.Cleanup(func() { _ = s.store.Close() })
	s.broker.Live = func(context.Context) []session.Session {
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

func placesHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func (s *testService) workV2() *core.WorkSystemV2 { return core.NewWorkSystemV2(s.store) }

func recordPlace(t *testing.T, home, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	slug, _ := transcript.ClaudeProjectSlugs(dir)
	folder := filepath.Join(home, ".claude", "projects", slug)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	line, err := json.Marshal(map[string]string{"type": "user", "cwd": dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "c6000001-0000-4000-8000-000000000001.jsonl"), append(line, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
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
