package sessionfeatures

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func testService(t *testing.T) (*Service, *orchestrator.Broker) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	broker := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(dir)},
			Dir:       dir,
		},
	})
	svc := New(Options{StateDir: dir})
	svc.BindRuntime(Runtime{Store: st, Broker: daemonports.NewSessionFeatureBroker(broker)})
	return svc, broker
}

type featureRouter struct {
	handler http.Handler
	local   string
	reader  string
	machine string
}

func mountFeatureRouter(t *testing.T, svc *Service, modules ...httptransport.RouteModule) featureRouter {
	t.Helper()
	handler, gate, err := daemonports.NewRouter(config.Config{Dir: svc.dir}, append([]httptransport.RouteModule{svc}, modules...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	local, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	_, reader, err := gate.Authority().AddDeviceWithPermission("read-only device", true)
	if err != nil {
		t.Fatal(err)
	}
	machine, err := gate.MachineToken()
	if err != nil {
		t.Fatal(err)
	}
	return featureRouter{handler: handler, local: local, reader: reader, machine: machine}
}

func (f featureRouter) call(method, path, body, key, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token == f.machine {
		req.Header.Set("X-Clawdline-Orchestrator", token)
	} else {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

type featureTestRoutes []httptransport.RouteSpec

func (routes featureTestRoutes) Routes() []httptransport.RouteSpec { return routes }

func serviceForTitle(t *testing.T, item session.Session) (*Service, featureRouter) {
	t.Helper()
	s, _ := testService(t)
	s.runtime.Find = func(context.Context, string) (session.Session, error) { return item, nil }
	s.runtime.OwnOverlay = func(context.Context, []ownrecords.Live) (ownrecords.Own, error) {
		return ownrecords.Own{}, nil
	}
	s.runtime.RecheckPinnedTarget = func(http.ResponseWriter, *http.Request, string) bool { return true }
	title := httptransport.RouteSpec{
		Route:  httptransport.Route{Method: "*", Pattern: "/v1/sessions/"},
		Policy: httptransport.MustPolicyForRoute("/v1/sessions/"),
		Handle: func(w http.ResponseWriter, r *http.Request) {
			for _, verb := range []string{"title", "smart-title"} {
				if id, ok := daemonports.SessionVerbIs(r, verb, http.MethodPost); ok {
					s.titleRoute(r.Context(), w, r, id, verb)
					return
				}
			}
			httptransport.WriteNoSuchRoute(w, r)
		},
	}
	machine := httptransport.RouteSpec{
		Route:  httptransport.Route{Method: "*", Pattern: "/v1/orchestrator/sessions/"},
		Policy: httptransport.MustPolicyForRoute("/v1/orchestrator/sessions/"),
		Handle: func(w http.ResponseWriter, r *http.Request) {
			id := strings.TrimPrefix(httptransport.RoutePath(r), "/v1/orchestrator/sessions/")
			s.machineTitleRoute(w, r, httptransport.DecodeSegment(strings.TrimSuffix(id, "/smart-title")))
		},
	}
	return s, mountFeatureRouter(t, s, featureTestRoutes{title, machine})
}

func (f featureRouter) title(verb, id, key, body string) *httptest.ResponseRecorder {
	return f.call(http.MethodPost, "/v1/sessions/"+url.PathEscape(id)+"/"+verb, body, key, f.local)
}

func codeOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var result struct {
		Code string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("invalid refusal %d %s: %v", rec.Code, rec.Body, err)
	}
	return result.Code
}
