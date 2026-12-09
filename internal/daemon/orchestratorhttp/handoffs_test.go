package orchestratorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// asJSON is a value as the generic JSON a client decodes.
func asJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// The broker's hand-over types reach the wire through their contract types,
// and nothing is lost on the way: every field set on the broker's side comes
// out under the same name (DG-5: one spelling, the contract's).
func TestTheHandOverTypesAreTheContracts(t *testing.T) {
	window := int64(120000)
	opened := &orchestratorOpened{TerminalID: "%1", Backend: "tmux", OpenedAt: 3, AutoCompactWindow: &window}
	h := brokerstate.Handoff{ID: "h", State: "delivered", ProjectDir: "/p", Dir: "/d", Title: "t", FromSession: "s",
		FromTerm: "%0", Plain: true, Assistant: "claude", Model: "haiku", CreatedAt: 1, TypeAttemptedAt: 2,
		DeliveredAt: 2, Failure: "f", Receipt: "r"}
	raw, _ := json.Marshal(h)
	var withOpened map[string]any
	_ = json.Unmarshal(raw, &withOpened)
	withOpened["opened"] = asJSON(t, opened)
	body, _ := json.Marshal(withOpened)
	_ = json.Unmarshal(body, &h)
	if got, want := asJSON(t, wireHandoff(h)), asJSON(t, h); !reflect.DeepEqual(got, want) {
		t.Fatalf("handoff:\n got %v\nwant %v", got, want)
	}
	a := model.RootAssignment{ID: "i", RequestID: "q", Assistant: "claude", Model: "m", ProjectDir: "/p",
		Label: "l", State: "briefed", Assignment: model.Assignment{Objective: "o", Scope: "s", Constraints: "c",
			RelevantReferences: "r", Acceptance: "a"}, CreatedAt: 1, Ownership: "independent_root", BriefPath: "/b",
		BriefAttemptedAt: 2, BriefedAt: 3, Failure: "f", Persona: "architect",
		Closure: &model.RootAssignmentClosure{TerminalID: "%2", Method: "close", Safe: true, ClosedAt: 4},
		Cleanup: &model.RootCleanupEligibility{Completion: true, Owner: "unknown", Scratch: "unregistered",
			Preservation: "unverified", Reason: "owner_unknown", NextOwner: "broker"}}
	if got, want := asJSON(t, wireAssignment(a)), asJSON(t, a); !reflect.DeepEqual(got, want) {
		t.Fatalf("root assignment:\n got %v\nwant %v", got, want)
	}
	g := outboxsvc.GraphView{ID: "g", Destination: "d", Frontier: []string{"a"}, Conflicts: []string{"x"},
		Nodes: []outboxsvc.GraphNodeView{{GraphNode: outboxsvc.GraphNode{ID: "a", Title: "t", Kind: "review",
			DependsOn: []string{"b"}, Acceptance: []string{"x"}}, State: "ready", Task: "k"}}}
	var wire contract.BrokerGraph
	recast(g, &wire)
	if got, want := asJSON(t, wire), asJSON(t, g); !reflect.DeepEqual(got, want) {
		t.Fatalf("graph:\n got %v\nwant %v", got, want)
	}
	// The control: a contract type missing a field the broker sends is
	// caught by the same comparison.
	var short struct {
		ID string `json:"handoff_id"`
	}
	recast(h, &short)
	if reflect.DeepEqual(asJSON(t, short), asJSON(t, h)) {
		t.Fatal("the comparison cannot tell a lost field")
	}
}

type orchestratorOpened struct {
	TerminalID string `json:"terminal_id"`
	Backend    string `json:"backend"`
	OpenedAt   int64  `json:"opened_at"`
	// The window a session was opened with (orchestrator compact.go).
	AutoCompactWindow *int64 `json:"auto_compact_window"`
}

// Every hand-over route is the orchestrator token's, reads included, and the
// sweep's POST is a dry run unless the body says otherwise.
func TestTheHandOverRoutesAreTheMachines(t *testing.T) {
	broker := moduleBroker(t)
	handler, local, machine := moduleRouter(t, broker.Ledger.Dir, New(Runtime{Broker: broker, Store: broker.Ledger.Store.Events.(*store.Store)}))
	for _, target := range []string{"/v1/orchestrator/handoffs", "/v1/orchestrator/root-assignments",
		"/v1/orchestrator/graphs", "/v1/orchestrator/reclaim"} {
		if rec := serve(t, handler, http.MethodGet, target, local, "", false); rec.Code != http.StatusForbidden {
			t.Errorf("%s without the token: %d", target, rec.Code)
		}
		if rec := serve(t, handler, http.MethodGet, target, machine, "", true); rec.Code != http.StatusOK {
			t.Errorf("%s with it: %d %s", target, rec.Code, rec.Body)
		}
	}
	rec := serve(t, handler, http.MethodPost, "/v1/orchestrator/reclaim", machine, "", true)
	var rep contract.BrokerReclaimReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil || !rep.DryRun {
		t.Fatalf("a POST with no body: %d %s", rec.Code, rec.Body)
	}
}

// Upload is a machine-authenticated field of the closed handoff request.
func TestHandoffRouteAcceptsUploadedSummaryAndRequiresMachineAuth(t *testing.T) {
	broker := moduleBroker(t)
	handler, local, machine := moduleRouter(t, broker.Ledger.Dir, New(Runtime{Broker: broker, Store: broker.Ledger.Store.Events.(*store.Store)}))
	const path = "/v1/orchestrator/handoffs"
	const body = `{"handoff_id":"invalid","summary":"summary","milestone":true}`
	if rec := serve(t, handler, http.MethodPost, path, local, body, false); rec.Code != http.StatusForbidden {
		t.Fatalf("local request: %d %s", rec.Code, rec.Body)
	}
	if rec := serve(t, handler, http.MethodPost, path, machine, body, true); rec.Code != http.StatusUnprocessableEntity ||
		strings.Contains(rec.Body.String(), "unknown_field") {
		t.Fatalf("machine request: %d %s", rec.Code, rec.Body)
	}
}

func TestRootAssignmentReadProjectsIndependentCleanupGates(t *testing.T) {
	broker := moduleBroker(t)
	handler, _, machine := moduleRouter(t, broker.Ledger.Dir, New(Runtime{Broker: broker, Store: broker.Ledger.Store.Events.(*store.Store)}))
	ctx := context.Background()
	a := model.RootAssignment{ID: "10000000-0000-4000-8000-000000000001", State: model.AssignmentBriefed,
		Assistant: "codex", ProjectDir: t.TempDir(), BriefPath: broker.Coordination.AssignmentRoot() + "/brief/ASSIGNMENT.md",
		Closure: &model.RootAssignmentClosure{TerminalID: "%4", Method: "close", Safe: true, ClosedAt: 4}}
	withExecutor := asJSON(t, a)
	withExecutor["executor"] = orchestratorOpened{TerminalID: "%4", Backend: "tmux", OpenedAt: 1}
	executorBody, _ := json.Marshal(withExecutor)
	if err := json.Unmarshal(executorBody, &a); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(a)
	if err := proposalstore.NewHandover(broker.Ledger.Store.Events.(*store.Store).DB()).CreateOpened(ctx, ledger.TableRootAssignments, ledger.Opened{ID: a.ID, State: a.State,
		Record: body, CreatedAt: time.Now(), UpdatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	broker.Beat.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Complete: true, Sessions: []session.Session{{ID: "%8"}}, Sources: map[string]bool{"tmux": true}}
	}
	broker.Host.Processes = brokerstate.ProcessPortFuncs{OnCWDs: func(context.Context) ([]string, error) { return nil, nil }}
	rec := serve(t, handler, http.MethodGet, "/v1/orchestrator/root-assignments/"+a.ID, machine, "", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("read: %d %s", rec.Code, rec.Body.String())
	}
	var got contract.BrokerRootAssignmentEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.RootAssignment.Closure == nil || got.RootAssignment.Cleanup == nil ||
		!got.RootAssignment.Cleanup.Completion || got.RootAssignment.Cleanup.Owner != "absent" ||
		got.RootAssignment.Cleanup.Eligible || got.RootAssignment.Cleanup.Reason != "scratch_not_registered" {
		t.Fatalf("projection: %+v", got.RootAssignment)
	}
	stored, err := broker.Coordination.RootAssignmentByID(ctx, a.ID)
	if err != nil || stored.Cleanup != nil {
		t.Fatalf("transient cleanup was stored: %+v %v", stored, err)
	}
}
