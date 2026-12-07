package projectsops

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

// sessionSubroutes represents the transport's shared Session prefix.
type sessionSubroutes struct{ service *Service }

func (m sessionSubroutes) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{
		{
			Route:  httptransport.Route{Method: "*", Pattern: "/v1/sessions/"},
			Policy: httptransport.MustPolicyForRoute("/v1/sessions/"),
			Handle: func(w http.ResponseWriter, r *http.Request) {
				if !m.service.HandleSessionRoute(w, r) {
					httptransport.WriteNoSuchRoute(w, r)
				}
			},
		},
	}
}

type routerFixture struct {
	service                        *Service
	handler                        http.Handler
	icons                          *icon.Registry
	local, machine, reader, sender string
	place, root                    string
}

func newTestService(t *testing.T, opts Options) *Service {
	t.Helper()
	service, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func newRouterFixture(t *testing.T, svc *Service, modules ...httptransport.RouteModule) routerFixture {
	t.Helper()
	h, gate, err := daemonports.NewRouter(config.Config{Dir: svc.stateDir, Port: 7757}, append([]httptransport.RouteModule{svc}, modules...)...)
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
	_, reader, err := gate.Authority().AddDeviceWithPermission("reader", true)
	if err != nil {
		t.Fatal(err)
	}
	_, sender, err := gate.Authority().AddDevice("sender", auth.NewCaps(auth.Read, auth.Send), false)
	if err != nil {
		t.Fatal(err)
	}
	return routerFixture{service: svc, handler: h, local: local, machine: machine, reader: reader, sender: sender}
}

func newProjectFixture(t *testing.T, opts Options) routerFixture {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	opts.StateDir = filepath.Join(home, "state")
	root := filepath.Join(home, "project")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(opts.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const place = "project-fixture"
	project := workv2.ProjectWire{ID: place, Path: root}
	runtime := daemonports.ProjectsOpsRuntime{
		Store:   st,
		Project: func(_ context.Context, id string) (workv2.ProjectWire, bool) { return project, id == place },
		Projects: func(context.Context) map[string]workv2.ProjectWire {
			return map[string]workv2.ProjectWire{place: project}
		},
		AdmitPinnedTarget: func(http.ResponseWriter, *http.Request, string) bool { return true },
	}
	svc := newTestService(t, opts)
	svc.BindRuntime(runtime)
	svc.projectReaders().places.Fixture = []string{root}
	f := newRouterFixture(t, svc, sessionSubroutes{svc})
	f.place, f.root = place, root
	f.icons = svc.Icons()
	return f
}

func (f routerFixture) request(method, path, body, key, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	if token != "" && token == f.machine {
		r.Header.Set("X-Clawdline-Orchestrator", token)
	} else if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

func (f routerFixture) bindSessions(items ...session.Session) {
	find := func(_ context.Context, id string) (session.Session, error) {
		for _, item := range items {
			if item.ID == id {
				return item, nil
			}
		}
		return session.Session{}, app.Refusal{Code: "session_not_found", Detail: "Unknown fixture Session"}
	}
	f.service.runtime.FindSession = find
	f.service.runtime.FindSessionForRead = find
	f.service.runtime.SessionTodoConversation = func(ctx context.Context, id string, _ bool) (string, error) {
		item, err := find(ctx, id)
		return item.ConversationID, err
	}
}

type cloudProjectFixture struct {
	routerFixture
	bridge cloudops.Bridge
}

func newCloudProjectFixture(f routerFixture) cloudProjectFixture {
	return cloudProjectFixture{routerFixture: f, bridge: cloudops.Bridge{
		MachineID: "mac-01",
		Router: cloudtransport.Router{
			Handler: f.handler, Authorize: cloudtransport.LocalAuthorizer(f.local, f.machine),
		},
		AllowCommands: func() bool { return true },
	}}
}

// ask gives the Bridge the plaintext of a viewer's command.
func (f cloudProjectFixture) ask(t *testing.T, seq uint64, body map[string]any) cloudops.Answer {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return f.bridge.Handle(t.Context(), cloudops.Command{
		Channel: "ctl/mac-01", Class: cloudops.ClassCtl, Sender: "web_viewer-01", Sequence: seq, Plaintext: raw,
	})
}
