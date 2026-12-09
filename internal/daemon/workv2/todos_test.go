package workv2

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/taskstore"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// todoProcesses is a process table that answers one fixed reading.
type todoProcesses struct{ inv session.Inventory }

func (p todoProcesses) Scan(context.Context) (session.Inventory, error) { return p.inv, nil }

// A person reads a session's to-dos from its detail (T6), by the id on its
// row: the list is the conversation's, found through a reading of the machine,
// and a session whose conversation is not known is said to be that — not
// answered with an empty list.
func TestAPersonReadsASessionsTodosFromItsRow(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	const conv = "5a1d0c7e-0000-4000-8000-00000000c0de"
	id := "70d0e002-0000-4000-8000-000000000002"
	// Relative to now: a fixed instant ages past the long-lived threshold as
	// the calendar moves, and turns this test red on a day nobody changed
	// anything.
	at := time.Now().Add(-time.Hour)
	todo := work.Todo{ID: work.TodoID(work.OriginDispatch, id), Origin: work.OriginDispatch, Task: id,
		Title: "t", Owner: conv, OwnerAssistant: "claude", State: work.TodoStateOpen,
		Reason: work.ReasonDispatched, CreatedAt: at, UpdatedAt: at}
	if _, err := st.Tasks.Broker.CreateBrokerTaskTx(ctx, ledger.BrokerRow{ID: id, Project: "/p", Assistant: "claude",
		State: "briefed", CreatedAt: at, SecretHash: "h",
		Record: []byte(`{"task_id":"` + id + `","kind":"custom","state":"briefed"}`)}, nil, nil,
		func(tx *taskstore.Tx) error { return tx.Todos().PutTodo(todo, nil) }); err != nil {
		t.Fatal(err)
	}
	reading := session.Inventory{Provenance: "ps", Complete: true, Sessions: []session.Session{
		{ID: "%91", TTY: "ttys091", Assistant: "claude", ConversationID: conv},
		{ID: "%92", TTY: "ttys092", Assistant: "claude"},
	}}
	actions := app.Actions{Inventory: app.Inventory{Process: todoProcesses{reading}}}
	s := New(dir)
	s.BindRuntime(Runtime{Store: st, Broker: daemonports.NewWorkBroker(orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(dir)},
			Dir:       dir,
		},
	})),
		FindSessionForRead: actions.FindForRead})
	fixture := newWorkFixture(t, dir, s, testRoute("/v1/sessions/{id}/todos", httptransport.MustPolicyForRoute("/v1/sessions/"),
		func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				s.SessionTodosRead(w, r, r.PathValue("id"))
				return
			}
			httptransport.WriteNoSuchRoute(w, r)
		}))
	get := func(target, method string) *httptest.ResponseRecorder {
		return fixture.serve(fixture.person(method, target, "", ""))
	}

	rec := get("/v1/sessions/%2591/todos", http.MethodGet)
	var body struct {
		SessionID string `json:"session_id"`
		Todos     []struct {
			ID string `json:"id"`
		} `json:"todos"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("a session with a conversation: %d %s", rec.Code, rec.Body)
	}
	if body.SessionID != conv || len(body.Todos) != 1 || body.Todos[0].ID != todo.ID {
		t.Fatalf("answer %s", rec.Body)
	}
	if rec := get("/v1/sessions/%2592/todos", http.MethodGet); rec.Code != http.StatusConflict ||
		!json.Valid(rec.Body.Bytes()) || !strings.Contains(rec.Body.String(), `"conversation_unknown"`) {
		t.Fatalf("a session with no conversation: %d %s", rec.Code, rec.Body)
	}
	if rec := get("/v1/sessions/%2599/todos", http.MethodGet); rec.Code != http.StatusNotFound {
		t.Fatalf("a session a complete reading does not hold: %d %s", rec.Code, rec.Body)
	}
	// Read, never written: a POST is not this route.
	if rec := get("/v1/sessions/%2591/todos", http.MethodPost); rec.Code != http.StatusNotImplemented {
		t.Fatalf("a POST was taken as the read: %d", rec.Code)
	}
}

// The to-do list is the session's, read with the machine token that
// dispatched the work — never a device's, and never written through a route.
func TestASessionsTodosAreReadWithTheMachineToken(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	const conv = "379d0000-0000-4000-8000-000000000001"
	id := "70d0e001-0000-4000-8000-000000000001"
	// Relative to now: a fixed instant ages past the long-lived threshold as
	// the calendar moves, and turns this test red on a day nobody changed
	// anything.
	at := time.Now().Add(-time.Hour)
	todo := work.Todo{ID: work.TodoID(work.OriginDispatch, id), Origin: work.OriginDispatch, Task: id,
		Title: "t", Owner: conv, OwnerAssistant: "claude", State: work.TodoStateOpen,
		Reason: work.ReasonDispatched, CreatedAt: at, UpdatedAt: at}
	if _, err := st.Tasks.Broker.CreateBrokerTaskTx(ctx, ledger.BrokerRow{ID: id, Project: "/p", Assistant: "claude",
		State: "briefed", CreatedAt: at, SecretHash: "h",
		Record: []byte(`{"task_id":"` + id + `","kind":"custom","state":"briefed"}`)}, nil, nil,
		func(tx *taskstore.Tx) error { return tx.Todos().PutTodo(todo, nil) }); err != nil {
		t.Fatal(err)
	}
	s := New(dir)
	s.BindRuntime(Runtime{Store: st, Broker: daemonports.NewWorkBroker(orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(dir)},
			Dir:       dir,
		},
	}))})
	fixture := newWorkFixture(t, dir, s, testRoute("/v1/orchestrator/sessions/{id}/todos", httptransport.MustPolicyForRoute("/v1/orchestrator/sessions/"),
		func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				s.SessionTodos(w, r, r.PathValue("id"))
				return
			}
			httptransport.WriteNoSuchRoute(w, r)
		}))
	get := func(target string, machine bool, method string) *httptest.ResponseRecorder {
		if machine {
			return fixture.serve(fixture.agent(method, target, "", ""))
		}
		return fixture.serve(fixture.person(method, target, "", ""))
	}

	path := "/v1/orchestrator/sessions/" + conv + "/todos"
	if rec := get(path, false, http.MethodGet); rec.Code != http.StatusForbidden {
		t.Fatalf("without the machine token: %d %s", rec.Code, rec.Body)
	}
	rec := get(path, true, http.MethodGet)
	if rec.Code != http.StatusOK {
		t.Fatalf("with it: %d %s", rec.Code, rec.Body)
	}
	var body struct {
		OK        bool           `json:"ok"`
		SessionID string         `json:"session_id"`
		State     string         `json:"state"`
		Counts    map[string]int `json:"counts"`
		Todos     []struct {
			ID         string   `json:"id"`
			TaskID     string   `json:"task_id"`
			WorkID     *string  `json:"work_id"`
			State      string   `json:"state"`
			Reason     string   `json:"reason"`
			ClosedAt   *int64   `json:"closed_at"`
			Escalation []string `json:"escalation"`
		} `json:"todos"`
		NextCursor *string `json:"next_cursor"`
		PageSize   int     `json:"page_size"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.OK || body.SessionID != conv || body.State != "outstanding" || len(body.Todos) != 1 ||
		body.Counts["open"] != 1 || body.Counts["done"] != 0 || body.NextCursor != nil || body.PageSize == 0 {
		t.Fatalf("answer %s", rec.Body)
	}
	got := body.Todos[0]
	if got.ID != todo.ID || got.TaskID != id || got.WorkID != nil || got.State != "open" || got.ClosedAt != nil ||
		len(got.Escalation) != 1 || got.Escalation[0] != "cross_session" {
		t.Fatalf("row %s", rec.Body)
	}
	if rec := get(path+"?state=closed", true, http.MethodGet); rec.Code != http.StatusOK {
		t.Fatalf("closed: %d", rec.Code)
	}
	if rec := get(path+"?limit=5", true, http.MethodGet); rec.Code != http.StatusBadRequest {
		t.Fatalf("an unknown parameter answered %d", rec.Code)
	}
	// Nothing writes a to-do through a route: no such route.
	if rec := get(path, true, http.MethodPost); rec.Code != http.StatusNotImplemented {
		t.Fatalf("a POST answered %d", rec.Code)
	}
}
