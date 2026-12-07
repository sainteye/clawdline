package configops

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/workv2"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const (
	handoffSource      = "10000000-0000-4000-8000-000000000001"
	handoffTarget      = "10000000-0000-4000-8000-000000000002"
	handoffAgentRoute  = "/v1/work/v2/agent/human-interventions"
	handoffPersonRoute = "/v1/work/v2/human-interventions/"
)

type handoffFixture struct {
	*fixture
	machine string
	actor   string
}

type handoffNote struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

func newHandoffFixture(t *testing.T) (*handoffFixture, string, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := New(Options{StateDir: dir})
	s.BindRuntime(Runtime{
		Store: st,
		LiveRootSession: func(_ context.Context, conversation string) (session.Session, error) {
			if conversation == handoffTarget {
				return session.Session{ID: "pane-target"}, nil
			}
			return session.Session{ID: "pane-source"}, nil
		},
	})
	f := newServiceFixture(t, s, testRoutes{
		{
			Route:  httptransport.Route{Method: "*", Pattern: handoffPersonRoute},
			Policy: httptransport.PolicyMachineOrSend,
			Handle: func(w http.ResponseWriter, r *http.Request) {
				actor, ok := daemonports.RequirePersonWorkV2(w, r)
				if !ok {
					return
				}
				parts := strings.Split(strings.TrimPrefix(httptransport.RoutePath(r), handoffPersonRoute), "/")
				s.SubmitSecretHandoff(w, r, strings.TrimPrefix(parts[0], "conversation:"), parts[1], actor)
			},
		},
		{
			Route:  httptransport.Route{Method: "*", Pattern: handoffAgentRoute + "/"},
			Policy: httptransport.PolicyMachine,
			Handle: func(w http.ResponseWriter, r *http.Request) {
				id := strings.TrimSuffix(strings.TrimPrefix(httptransport.RoutePath(r), handoffAgentRoute+"/"), "/claim")
				s.ClaimSecretHandoff(w, r, id)
			},
		},
		{
			Route:  httptransport.Route{Method: "*", Pattern: handoffAgentRoute},
			Policy: httptransport.PolicyMachine,
			Handle: func(w http.ResponseWriter, r *http.Request) {
				var seed app.CreateHumanIntervention
				raw, ok := daemonports.ReadWorkV2Body(w, r, &seed)
				if !ok {
					return
				}
				seed.TargetConversation = handoffTarget
				workv2.WritePersonSessionNote(w, r, s.runtime.Store, "fixture-agent", raw, seed)
			},
		},
	})
	machine, err := f.gate.MachineToken()
	if err != nil {
		t.Fatal(err)
	}
	actor := "device:" + f.gate.Authority().Verify(f.sender).Device
	return &handoffFixture{fixture: f, machine: machine, actor: actor}, handoffSource, handoffTarget
}

func (f *handoffFixture) callHandoff(method, path, body, key string, machine bool) *httptest.ResponseRecorder {
	if !machine {
		return f.callKeyed(method, path, body, f.sender, key)
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	req.Header.Set("X-Clawdline-Orchestrator", f.machine)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}
