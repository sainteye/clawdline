package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/coordinator"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// intWorkSessionItemServer is a daemon whose live registry holds one assistant
// Session working in a Project of its own, and the Project's catalog id.
func intWorkSessionItemServer(t *testing.T) (*intWorkFixture, *intWorkPane, string) {
	t.Helper()
	canonical := intWorkNewProject(t)
	p := &intWorkPane{s: session.Session{ID: "pane-4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		CWD: canonical, ConversationID: "10000000-0000-4000-8000-000000000004", State: session.StateIdle}}
	s := intWorkPaneServer(t, p)
	s.broker.Host.Live = func(context.Context) []session.Session { return []session.Session{p.s} }
	for _, place := range listProjectPlaces(s.Server, liveDirectories(s.Server, context.Background()), 40) {
		if got, _ := projects.CanonicalProjectKey(place.Path); got == canonical {
			return s, p, place.ID
		}
	}
	t.Fatalf("the Session's Project is not in the catalog: %s", canonical)
	return nil, nil, ""
}

func intWorkSessionItemBody(t *testing.T, session, run, project, kind string, steps ...string) string {
	t.Helper()
	body := map[string]any{"session_id": session, "via": map[string]string{"run": run}, "project_id": project,
		"kind": kind, "title": "Tidy the release notes", "description": "The person asked for this.\n- draft\n- review",
		"acceptance_criteria": "The release notes are ready to publish."}
	if len(steps) > 0 {
		body["steps"] = steps
	}
	b, _ := json.Marshal(body)
	return string(b)
}

// intWorkSelfAssigned is a create body that also asks {"assign":{"mode":"self"}}:
// the Session takes the item it creates.
func intWorkSelfAssigned(t *testing.T, body string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	m["assign"] = map[string]string{"mode": "self"}
	b, _ := json.Marshal(m)
	return string(b)
}

func intWorkIssueTestRun(t *testing.T, s *intWorkFixture, p *intWorkPane, text string) string {
	t.Helper()
	run, err := runs(s.Server).Issue(context.Background(), p.s, "local", text)
	if err != nil {
		t.Fatal(err)
	}
	return run.ID
}

func TestASessionCreatesAnItemOnThePersonsMessageAndThePersonSeesTheirWords(t *testing.T) {
	s, p, project := intWorkSessionItemServer(t)
	run := intWorkIssueTestRun(t, s, p, "Make a Board item: draft, check and publish the notes")
	body := intWorkSelfAssigned(t, intWorkSessionItemBody(t, p.s.ConversationID, run, project, "feature", "draft", "check", "publish"))

	rec := httptest.NewRecorder()
	s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items", body, "session-item-1"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		OK              bool            `json:"ok"`
		Assigned        bool            `json:"assigned"`
		AssignmentState string          `json:"assignment_state"`
		Item            intWorkItemWire `json:"item"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	it := created.Item
	if !created.Assigned || created.AssignmentState != "assigned" || it.Phase != "assigned" || it.OwnerSession == nil || *it.OwnerSession != p.s.ConversationID ||
		it.CreatedBy != work.ActorViaSession+run || len(it.Assignments) != 1 ||
		it.Assignments[0].State != "active" || it.Assignments[0].TerminalID != p.s.ID ||
		it.AcceptanceCriteria != "The release notes are ready to publish." || it.AcceptanceVersion != 1 ||
		it.AcceptanceDigest != work.AcceptanceDigest("The release notes are ready to publish.") ||
		it.GateSnapshotCycle != 1 || !it.PlanningGate || it.VerifyGate {
		t.Fatalf("item: %s", rec.Body)
	}
	var titles []string
	for _, st := range it.Steps {
		titles = append(titles, st.Title)
	}
	if strings.Join(titles, "|") != "draft|check|publish" {
		t.Fatalf("steps: %v", titles)
	}
	if it.CreatedVia == nil || it.CreatedVia.Run != run || it.CreatedVia.At == 0 ||
		it.CreatedVia.Excerpt != "Make a Board item: draft, check and publish the notes" {
		t.Fatalf("created_via: %+v", it.CreatedVia)
	}
	// The Session asked for it: nothing is typed into its terminal, and none of
	// the steps became a Session to-do.
	if effects := p.intWorkDone(); len(effects) != 0 {
		t.Fatalf("the route typed into the Session: %v", effects)
	}
	if rows := intWorkOwnTodoRows(t, s); len(rows) != 0 {
		t.Fatalf("steps became %d Session to-dos", len(rows))
	}

	// The same key and body answer what was stored; another body is refused.
	replay := httptest.NewRecorder()
	s.intWorkServe(replay, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items", body, "session-item-1"))
	if replay.Code != http.StatusCreated || replay.Body.String() != rec.Body.String() ||
		replay.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d %s", replay.Code, replay.Body)
	}
	reused := httptest.NewRecorder()
	s.intWorkServe(reused, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items",
		intWorkSessionItemBody(t, p.s.ConversationID, run, project, "issue"), "session-item-1"))
	if reused.Code == http.StatusCreated {
		t.Fatalf("a reused key wrote: %d %s", reused.Code, reused.Body)
	}

	// A person's read of the Board carries the provenance; a person's own item
	// carries none.
	person := httptest.NewRecorder()
	s.intWorkServe(person, intWorkPersonRequest(http.MethodPost, "/v1/work/v2/items",
		`{"project_id":"`+project+`","kind":"issue","title":"Mine","description":"Mine"}`, "person-item"))
	if person.Code != http.StatusCreated || strings.Contains(person.Body.String(), "created_via") {
		t.Fatalf("person item: %d %s", person.Code, person.Body)
	}
	list := httptest.NewRecorder()
	s.intWorkServe(list, httptest.NewRequest(http.MethodGet, "/v1/work/v2/items?status=open", nil))
	if list.Code != http.StatusOK || strings.Count(list.Body.String(), `"created_via":{"run":"`+run+`"`) != 1 {
		t.Fatalf("list: %d %s", list.Code, list.Body)
	}
}

// A person often asks a Session to write an item up for later: without
// {"assign":{"mode":"self"}} the item is created unassigned, with its steps,
// and the answer says no assignment was requested.
func TestASessionCreatedItemIsUnassignedWithItsStepsByDefault(t *testing.T) {
	s, p, project := intWorkSessionItemServer(t)
	run := intWorkIssueTestRun(t, s, p, "Put the release notes on the Board for later: draft, check, publish")
	for _, kind := range []string{"feature", "issue", "epic"} {
		rec := httptest.NewRecorder()
		s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items",
			intWorkSessionItemBody(t, p.s.ConversationID, run, project, kind, "draft", "check", "publish"), "unassigned-"+kind))
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s: %d %s", kind, rec.Code, rec.Body)
		}
		var created struct {
			Assigned        bool            `json:"assigned"`
			AssignmentState string          `json:"assignment_state"`
			Item            intWorkItemWire `json:"item"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatal(err)
		}
		it := created.Item
		if created.Assigned || created.AssignmentState != "not_requested" || it.Phase != "created" ||
			it.OwnerSession != nil || len(it.Assignments) != 0 {
			t.Fatalf("%s arrived taken: %s", kind, rec.Body)
		}
		var titles []string
		for _, st := range it.Steps {
			titles = append(titles, st.Title)
		}
		if strings.Join(titles, "|") != "draft|check|publish" {
			t.Fatalf("%s steps: %v", kind, titles)
		}
		// The Session can still take it when the person later says so.
		intWorkClaim := httptest.NewRecorder()
		s.intWorkServe(intWorkClaim, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items/"+it.ID+"/claim",
			fmt.Sprintf(`{"expected_version":%d,"session_id":%q,"via":{"run":%q}}`, it.Version, p.s.ConversationID, run),
			"claim-"+kind))
		if intWorkClaim.Code != http.StatusOK || !strings.Contains(intWorkClaim.Body.String(), `"phase":"assigned"`) {
			t.Fatalf("%s claim: %d %s", kind, intWorkClaim.Code, intWorkClaim.Body)
		}
		full, err := workV2(s.Server).Item(context.Background(), it.ID)
		if err != nil || len(full.Steps) != 3 {
			t.Fatalf("%s: claiming wrote steps twice: %d %v", kind, len(full.Steps), err)
		}
	}
	if effects := p.intWorkDone(); len(effects) != 0 {
		t.Fatalf("the route typed into the Session: %v", effects)
	}
}

// {"mode":"self"} is the Session taking what it creates, and nothing else:
// it names no terminal, and Clawdfather never takes a Project item itself.
// Delegating to another Session stays Clawdfather's.
func TestSelfAssignmentIsTheCallerOnly(t *testing.T) {
	s, p, project := intWorkSessionItemServer(t)
	run := intWorkIssueTestRun(t, s, p, "make an item and do it")
	withAssign := func(assign map[string]string) string {
		var m map[string]any
		_ = json.Unmarshal([]byte(intWorkSessionItemBody(t, p.s.ConversationID, run, project, "issue")), &m)
		m["assign"] = assign
		b, _ := json.Marshal(m)
		return string(b)
	}
	for _, c := range []struct {
		name   string
		assign map[string]string
		status int
		code   string
	}{
		{"self with a terminal", map[string]string{"mode": "self", "terminal_id": "pane-9"},
			http.StatusUnprocessableEntity, "invalid_assignment"},
		{"another Session", map[string]string{"mode": "existing_session", "terminal_id": p.s.ID},
			http.StatusForbidden, "machine_delegation_required"},
	} {
		rec := httptest.NewRecorder()
		s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items", withAssign(c.assign), "self-"+c.name))
		if rec.Code != c.status || intWorkCodeOf(t, rec) != c.code {
			t.Fatalf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	items, _, err := workV2(s.Server).List(context.Background(), "", "", "all", "")
	if err != nil || len(items) != 0 {
		t.Fatalf("refusals wrote %d items (%v)", len(items), err)
	}
}

func TestUnregisteredMachineSessionCannotCreateProjectItem(t *testing.T) {
	s, p, project := intWorkSessionItemServer(t)
	p.s.CWD = projects.MachineWorkspace(s.cfg.Dir)
	run := intWorkIssueTestRun(t, s, p, "Create a Project Board item before delegation")
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items",
		intWorkSessionItemBody(t, p.s.ConversationID, run, project, "feature"), "machine-unregistered"))
	if rec.Code != http.StatusForbidden || intWorkCodeOf(t, rec) != "coordinator_required" {
		t.Fatalf("unregistered machine Session created work: %d %s", rec.Code, rec.Body.String())
	}
}

func intWorkRegisteredMachineItemServer(t *testing.T) (*intWorkFixture, *intWorkPane, *intWorkPane, string) {
	t.Helper()
	s, machine, project := intWorkSessionItemServer(t)
	projectPane := &intWorkPane{s: machine.s}
	projectPane.s.ID = "project-pane"
	projectPane.s.ConversationID = "20000000-0000-4000-8000-000000000004"
	machine.s.ID = "machine-pane"
	machine.s.CWD = projects.MachineWorkspace(s.cfg.Dir)
	machine.s.PID = os.Getpid()
	hosts := []ports.TerminalHost{machine, projectPane}
	s.ConfigureInventory(app.Inventory{Terminals: hosts, Screen: machine})
	s.broker.Host.Live = func(context.Context) []session.Session { return []session.Session{machine.s, projectPane.s} }
	c := machineCoordinator(s.Server)
	started := c.ProcessStart(machine.s.PID)
	if started.IsZero() {
		t.Skip("this platform did not expose the test process start")
	}
	role := coordinator.Record{ID: "30000000-0000-4000-8000-000000000004", Identity: coordinator.Identity{
		ConversationID: machine.s.ConversationID, TerminalID: machine.s.ID,
		Assistant: string(machine.s.Assistant), PID: machine.s.PID, ProcessStart: started,
	}, CWD: machine.s.CWD, Generation: 1, RegisteredAt: time.Now()}
	if err := s.store.Tasks.Coord.CommitCoordinator(context.Background(), nil, role, nil); err != nil {
		t.Fatal(err)
	}
	return s, machine, projectPane, project
}

func TestRegisteredClawdfatherCreatesItemThenDelegatesToProjectSession(t *testing.T) {
	s, machine, projectPane, project := intWorkRegisteredMachineItemServer(t)
	run := intWorkIssueTestRun(t, s, machine, "Create a Board item and delegate the engineering work")
	var body map[string]any
	if err := json.Unmarshal([]byte(intWorkSessionItemBody(t, machine.s.ConversationID, run, project, "feature", "implement")), &body); err != nil {
		t.Fatal(err)
	}
	body["assign"] = map[string]string{"mode": "existing_session", "terminal_id": projectPane.s.ID}
	encoded, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items", string(encoded), "machine-delegate"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create and delegate: %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Assigned        bool            `json:"assigned"`
		AssignmentState string          `json:"assignment_state"`
		Item            intWorkItemWire `json:"item"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.Assigned || got.AssignmentState != "assigned" || got.Item.OwnerSession == nil ||
		*got.Item.OwnerSession != projectPane.s.ConversationID || got.Item.Phase != "assigned" {
		t.Fatalf("Board item did not reach the Project owner: %v %s", err, rec.Body.String())
	}
	retry := httptest.NewRecorder()
	s.intWorkServe(retry, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items", string(encoded), "machine-delegate"))
	if retry.Code != http.StatusCreated || retry.Body.String() != rec.Body.String() {
		t.Fatalf("same delegation key did not replay one item: %d %s", retry.Code, retry.Body.String())
	}
}

func TestRegisteredClawdfatherDistinguishesUnassignedAndFailedDelegation(t *testing.T) {
	s, machine, _, project := intWorkRegisteredMachineItemServer(t)
	run := intWorkIssueTestRun(t, s, machine, "Create a Board item for engineering work")
	body := intWorkSessionItemBody(t, machine.s.ConversationID, run, project, "issue")
	created := httptest.NewRecorder()
	s.intWorkServe(created, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items", body, "machine-no-assign"))
	if created.Code != http.StatusCreated || !strings.Contains(created.Body.String(), `"assignment_state":"not_requested"`) ||
		strings.Contains(created.Body.String(), `"assigned":true`) {
		t.Fatalf("unassigned: %d %s", created.Code, created.Body)
	}
	var initial struct {
		Item intWorkItemWire `json:"item"`
	}
	_ = json.Unmarshal(created.Body.Bytes(), &initial)
	if initial.Item.OwnerSession != nil || initial.Item.Phase != "created" {
		t.Fatalf("unassigned item: %s", created.Body)
	}
	var request map[string]any
	_ = json.Unmarshal([]byte(body), &request)
	request["assign"] = map[string]string{"mode": "existing_session", "terminal_id": "missing-pane"}
	encoded, _ := json.Marshal(request)
	failed := httptest.NewRecorder()
	s.intWorkServe(failed, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items", string(encoded), "machine-failed-assign"))
	if failed.Code != http.StatusCreated || !strings.Contains(failed.Body.String(), `"assignment_state":"failed"`) ||
		!strings.Contains(failed.Body.String(), `"assignment_error"`) {
		t.Fatalf("failed assignment: %d %s", failed.Code, failed.Body)
	}
	// Clawdfather delegates; it never takes a Project item itself.
	self := httptest.NewRecorder()
	s.intWorkServe(self, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items",
		intWorkSelfAssigned(t, body), "machine-self"))
	if self.Code != http.StatusUnprocessableEntity || intWorkCodeOf(t, self) != "invalid_assignment" {
		t.Fatalf("Clawdfather self: %d %s", self.Code, self.Body)
	}
}

func TestMachineItemReceiptFailureKeepsTheCreatedItemForReplay(t *testing.T) {
	s, machine, projectPane, project := intWorkRegisteredMachineItemServer(t)
	run := intWorkIssueTestRun(t, s, machine, "Create and delegate this item")
	var request map[string]any
	_ = json.Unmarshal([]byte(intWorkSessionItemBody(t, machine.s.ConversationID, run, project, "feature")), &request)
	request["assign"] = map[string]string{"mode": "existing_session", "terminal_id": projectPane.s.ID}
	encoded, _ := json.Marshal(request)
	s.intWorkReplaceMachineItemReceipt = func(context.Context, receipt.Key, receipt.Answer) error {
		return errors.New("injected receipt update failure")
	}
	failed := httptest.NewRecorder()
	s.intWorkServe(failed, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items", string(encoded), "machine-receipt-fault"))
	if failed.Code != http.StatusInternalServerError || intWorkCodeOf(t, failed) != "receipt_update_failed" {
		t.Fatalf("receipt fault: %d %s", failed.Code, failed.Body)
	}
	replay := httptest.NewRecorder()
	s.intWorkServe(replay, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items", string(encoded), "machine-receipt-fault"))
	if replay.Code != http.StatusCreated || replay.Header().Get("Idempotent-Replayed") != "true" ||
		!strings.Contains(replay.Body.String(), `"assignment_state":"pending"`) {
		t.Fatalf("replay: %d %s", replay.Code, replay.Body)
	}
	var got struct {
		Item intWorkItemWire `json:"item"`
	}
	_ = json.Unmarshal(replay.Body.Bytes(), &got)
	items, _, err := s.store.Work.Items.WorkV2Items(context.Background(), "", "", "all", "", 100)
	if err != nil || len(items) != 1 || items[0].ID != got.Item.ID || !strings.Contains(failed.Body.String(), got.Item.ID) {
		t.Fatalf("duplicate or lost item: %+v, %v, %s", items, err, failed.Body)
	}
}

func TestMachineItemNewSessionDialogIsAwaitingUserNotAssigned(t *testing.T) {
	s, machine, projectPane, project := intWorkRegisteredMachineItemServer(t)
	dir := s.broker.Ledger.Dir
	s.replaceBroker(orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(s.store),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(dir)},
			Dir:       dir,
		},
		Dispatch: dispatchsvc.LaunchOptions{
			ScreenReadEvery: 10 * time.Millisecond,
		},
		Host: brokerstate.SessionHost{
			Launcher: intWorkOneTmuxPane{terminal: projectPane.s.ID},
			Live:     func(context.Context) []session.Session { return []session.Session{machine.s, projectPane.s} },
			TerminalIO: &brokerstate.TerminalPortFuncs{
				OnScreen: func(_ context.Context, id string) (string, bool) {
					return intWorkOrchestratorScreen(t, "codex-update"), id == projectPane.s.ID
				},
				OnType: func(context.Context, string, string) error { return nil },
			},
		},
	}))
	run := intWorkIssueTestRun(t, s, machine, "Create a Board item and delegate it to a new Session")
	var request map[string]any
	_ = json.Unmarshal([]byte(intWorkSessionItemBody(t, machine.s.ConversationID, run, project, "feature")), &request)
	request["assign"] = map[string]string{"mode": "new_session", "assistant": "codex"}
	encoded, _ := json.Marshal(request)
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items", string(encoded), "machine-dialog"))
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"assignment_state":"awaiting_user"`) ||
		!strings.Contains(rec.Body.String(), `"assigned":false`) {
		t.Fatalf("waiting assignment: %d %s", rec.Code, rec.Body)
	}
	var got struct {
		Item intWorkItemWire `json:"item"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Item.Phase != "assigning" || got.Item.OwnerSession != nil || got.Item.Condition == nil ||
		*got.Item.Condition != string(work.ConditionWaitingUser) {
		t.Fatalf("waiting Board item: %s", rec.Body)
	}
}

// Completing the idempotency receipt is part of the item transaction. The
// response projector therefore must not consult the terminal inventory: an
// unavailable terminal would otherwise hold the store's only connection and
// stop unrelated conversation and Board reads.
func TestCreatingAnItemDoesNotReadTerminalInventoryInsideTheStoreTransaction(t *testing.T) {
	s, _, project := intWorkSessionItemServer(t)
	base := s.Inventory().Read(context.Background())
	entered, release := make(chan struct{}), make(chan struct{})
	calls := 0
	s.intWorkUseInventory(func(ctx context.Context) session.Inventory {
		calls++
		if calls > 1 {
			select {
			case <-entered:
			default:
				close(entered)
			}
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return base
	})

	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		s.intWorkServe(rec, intWorkPersonRequest(http.MethodPost, "/v1/work/v2/items",
			`{"project_id":"`+project+`","kind":"issue","title":"Do not block","description":"Keep reads moving."}`,
			"inventory-outside-transaction"))
		close(done)
	}()

	select {
	case <-done:
		if rec.Code != http.StatusCreated {
			t.Fatalf("create: %d %s", rec.Code, rec.Body)
		}
		return
	case <-entered:
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, _, readErr := s.store.Work.Items.WorkV2Items(ctx, "", "", "open", "", 1)
	close(release)
	<-done
	if readErr != nil {
		t.Fatalf("an inventory read inside the item transaction blocked an unrelated store read: %v", readErr)
	}
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
}

func TestABoardPageReadsTheProjectCatalogOnce(t *testing.T) {
	s, _, project := intWorkSessionItemServer(t)
	intWorkPersonItem(t, s, project, "issue", "catalog-once-1")
	intWorkPersonItem(t, s, project, "feature", "catalog-once-2")
	base := s.Inventory().Read(context.Background())
	var scans atomic.Int32
	s.intWorkUseInventory(func(context.Context) session.Inventory {
		scans.Add(1)
		return base
	})

	rec := httptest.NewRecorder()
	s.intWorkServe(rec, httptest.NewRequest(http.MethodGet, "/v1/work/v2/items?status=open&q=Tidy", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if got := scans.Load(); got != 1 {
		t.Fatalf("one Board page scanned the terminal-backed Project catalog %d times, want 1", got)
	}
}

func TestASessionCreatedItemIsRefusedByNameAndWritesNothing(t *testing.T) {
	s, p, project := intWorkSessionItemServer(t)
	mine := intWorkIssueTestRun(t, s, p, "make an item")
	other, err := runs(s.Server).Issue(context.Background(), session.Session{ID: "pane-9",
		ConversationID: "10000000-0000-4000-8000-000000000009"}, "local", "not to you")
	if err != nil {
		t.Fatal(err)
	}
	tooMany := make([]string, store.WorkV2StepLimit+1)
	for i := range tooMany {
		tooMany[i] = "step"
	}
	for _, c := range []struct {
		name, body string
		status     int
		code       string
	}{
		{"no run", intWorkSessionItemBody(t, p.s.ConversationID, "", project, "feature"), http.StatusForbidden, "run_unknown"},
		{"unknown run", intWorkSessionItemBody(t, p.s.ConversationID, "0f0f0f0f-0000-4000-8000-000000000001", project, "feature"),
			http.StatusForbidden, "run_unknown"},
		{"another Session's run", intWorkSessionItemBody(t, p.s.ConversationID, other.ID, project, "feature"),
			http.StatusForbidden, "run_other_session"},
		{"no live Session", intWorkSessionItemBody(t, "10000000-0000-4000-8000-000000000999", mine, project, "feature"),
			http.StatusNotFound, "session_not_found"},
		{"unknown Project", intWorkSessionItemBody(t, p.s.ConversationID, mine, "nope", "feature"),
			http.StatusUnprocessableEntity, "project_not_found"},
		{"bad kind", intWorkSessionItemBody(t, p.s.ConversationID, mine, project, "chore"), http.StatusConflict, "invalid_kind"},
		{"too many steps", intWorkSessionItemBody(t, p.s.ConversationID, mine, project, "feature", tooMany...),
			http.StatusRequestEntityTooLarge, "too_many_steps"},
	} {
		rec := httptest.NewRecorder()
		s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items", c.body, "refused-"+c.name))
		if rec.Code != c.status || intWorkCodeOf(t, rec) != c.code {
			t.Fatalf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	// A person's device is not a Session.
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, intWorkPersonRequest(http.MethodPost, "/v1/work/v2/agent/items",
		intWorkSessionItemBody(t, p.s.ConversationID, mine, project, "feature"), "person-on-agent"))
	if rec.Code != http.StatusUnauthorized || intWorkCodeOf(t, rec) != "machine_required" {
		t.Fatalf("person: %d %s", rec.Code, rec.Body)
	}
	// Without a key nothing is written.
	rec = httptest.NewRecorder()
	s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items",
		intWorkSessionItemBody(t, p.s.ConversationID, mine, project, "feature"), ""))
	if rec.Code == http.StatusCreated {
		t.Fatalf("no key: %d %s", rec.Code, rec.Body)
	}
	items, _, err := workV2(s.Server).List(context.Background(), "", "", "all", "")
	if err != nil || len(items) != 0 {
		t.Fatalf("refusals wrote %d items (%v)", len(items), err)
	}

	// Five items on one message, and the sixth is refused.
	for i := 0; i < 5; i++ {
		rec := httptest.NewRecorder()
		s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items",
			intWorkSessionItemBody(t, p.s.ConversationID, mine, project, "issue"), "five-"+string(rune('a'+i))))
		if rec.Code != http.StatusCreated {
			t.Fatalf("item %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	rec = httptest.NewRecorder()
	s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items",
		intWorkSessionItemBody(t, p.s.ConversationID, mine, project, "issue"), "sixth"))
	if rec.Code != http.StatusTooManyRequests || intWorkCodeOf(t, rec) != "run_items_exhausted" {
		t.Fatalf("sixth: %d %s", rec.Code, rec.Body)
	}
}

func TestAnExpiredRunOrAChildCreatesNoItem(t *testing.T) {
	s, p, project := intWorkSessionItemServer(t)
	at := time.Now().Add(-work.RelayWindow - time.Minute)
	old := runs(s.Server)
	old.Now = func() time.Time { return at }
	expired := intWorkIssueTestRun(t, s, p, "yesterday")
	old.Now = nil
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items",
		intWorkSessionItemBody(t, p.s.ConversationID, expired, project, "feature"), "expired"))
	if rec.Code != http.StatusForbidden || intWorkCodeOf(t, rec) != "run_expired" {
		t.Fatalf("expired: %d %s", rec.Code, rec.Body)
	}

	r := brokerstate.Record{ID: "7a5c0000-0000-4000-8000-000000000002", Kind: "custom", Title: "child",
		Assistant: "claude", State: model.StateBriefed, CreatedAt: time.Now(),
		ChildTerminalID: p.s.ID, ChildBackend: "tmux", SpawnedAt: time.Now()}
	body, _ := json.Marshal(r)
	if _, err := s.store.Tasks.Broker.CreateBrokerTask(context.Background(), ledger.BrokerRow{ID: r.ID, Project: "/p",
		Assistant: "claude", State: string(r.State), CreatedAt: r.CreatedAt, SecretHash: "h", Record: body}, nil); err != nil {
		t.Fatal(err)
	}
	fresh := intWorkIssueTestRun(t, s, p, "today")
	rec = httptest.NewRecorder()
	s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items",
		intWorkSessionItemBody(t, p.s.ConversationID, fresh, project, "feature"), "child"))
	if rec.Code != http.StatusConflict || intWorkCodeOf(t, rec) != "child_session" {
		t.Fatalf("child: %d %s", rec.Code, rec.Body)
	}
	items, _, _ := workV2(s.Server).List(context.Background(), "", "", "all", "")
	if len(items) != 0 {
		t.Fatalf("refusals wrote %d items", len(items))
	}
}
