package sessionlifecycle

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/workv2"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type testRoute httptransport.RouteSpec

func (r testRoute) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{httptransport.RouteSpec(r)}
}

func mountRoute(t *testing.T, path string, policy httptransport.RoutePolicy, serve http.HandlerFunc) (http.Handler, *httptransport.GateHandle) {
	t.Helper()
	cfg := config.Config{Dir: t.TempDir(), Host: "127.0.0.1", Port: 7757}
	handler, gate, err := daemonports.NewRouter(cfg, testRoute{
		Route: httptransport.Route{Method: "*", Pattern: path}, Policy: policy, Handle: serve,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	return handler, gate
}

func localRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:47000"
	req.Header.Set("Content-Type", "application/json")
	return req
}

func codeOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var response struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("refusal was not JSON: %v: %s", err, rec.Body)
	}
	return response.Error
}

func fixtureStore(t *testing.T) (*store.Store, *orchestrator.Broker) {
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
	return st, broker
}

type testActions struct {
	read      func(context.Context) session.Inventory
	readKnown func(context.Context, string) (session.Session, error)
}

func (a testActions) FreshReading(ctx context.Context) session.Inventory { return a.read(ctx) }

func (a testActions) FindForRead(ctx context.Context, id string) (session.Session, error) {
	if a.readKnown != nil {
		return a.readKnown(ctx, id)
	}
	return a.Find(ctx, id)
}

func (a testActions) Find(ctx context.Context, id string) (session.Session, error) {
	return (app.Actions{Reading: app.NewInventoryReading(a.read, 0)}).Find(ctx, id)
}

type testCloseActions struct {
	close func(context.Context, session.Session, bool) (session.Session, error)
}

func (a testCloseActions) Close(ctx context.Context, id string, force bool) (session.Session, error) {
	return a.close(ctx, session.Session{ID: id}, force)
}

func (a testCloseActions) CloseAudited(ctx context.Context, target session.Session) (session.Session, error) {
	return a.close(ctx, target, false)
}

func (a testCloseActions) CancelAudited(ctx context.Context, target session.Session) (session.Session, error) {
	return a.close(ctx, target, true)
}

func (a testCloseActions) ClosePinned(ctx context.Context, id string, force bool, pid int, started time.Time) (session.Session, error) {
	return a.close(ctx, session.Session{ID: id, PID: pid, ExpectedStart: started}, force)
}

func testLive(row session.Session) ownrecords.Live {
	return ownrecords.Live{
		TerminalID: row.ID, Assistant: string(row.Assistant), ConversationID: row.ConversationID,
		PID: int64(row.PID), ProcessStart: ownrecords.ProcessStart(row.PID),
	}
}

type closeFixture struct {
	*Service
	store       *store.Store
	broker      *orchestrator.Broker
	row         session.Session
	evidence    daemonports.SessionCloseEvidence
	closed      []session.Session
	closeMethod string
}

func newCloseFixture(t *testing.T) *closeFixture {
	t.Helper()
	st, broker := fixtureStore(t)
	f := &closeFixture{
		Service: New(), store: st, broker: broker,
		row: session.Session{ID: "pane-4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
			ConversationID: "10000000-0000-4000-8000-000000000004", State: session.StateIdle},
		evidence: daemonports.SessionCloseEvidence{Closeability: contract.Closeability{
			State: contract.CloseabilityStateSafe, Version: "fixture-closeability",
		}},
	}
	read := func(context.Context) session.Inventory {
		return session.Inventory{Complete: true, Sessions: []session.Session{f.row}}
	}
	broker.Host.Live = func(ctx context.Context) []session.Session { return read(ctx).Sessions }
	work := workv2.New(broker.Ledger.Dir)
	work.BindRuntime(daemonports.WorkRuntime{Store: st, Broker: daemonports.NewWorkBroker(broker)})
	f.BindRuntime(daemonports.SessionLifecycleRuntime{
		Store: st, Broker: daemonports.NewSessionLifecycleBroker(broker), FreshReading: read, Reading: read,
		CloseEvidence: func(_ context.Context, _ session.Inventory, id string) (daemonports.SessionCloseEvidence, bool) {
			return f.evidence, id == f.row.ID
		},
		Actions: func() daemonports.SessionLifecycleActions { return testActions{read: read} },
		CloseActions: func(string) daemonports.SessionLifecycleCloseActions {
			return testCloseActions{close: func(_ context.Context, target session.Session, _ bool) (session.Session, error) {
				f.closed = append(f.closed, target)
				return target, nil
			}}
		},
		RecordAuditedRootClosure: func(_ context.Context, _ daemonports.WorkCloseAudit, _ session.Session, method string) error {
			f.closeMethod = method
			return nil
		},
		WorkViewerChanged:            func() {},
		AddUnacknowledgedCompletions: work.TransportHooks().AddUnacknowledgedCompletions,
	})
	return f
}
