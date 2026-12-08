package daemon

import ()

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const intWorkEpicOwnerConversation = "20000000-0000-4000-8000-000000000001"

// intWorkEpicChildrenServer is a server whose Board holds an Epic, in the pane's
// Project, owned by another conversation and already past its plan gate
// (the gate has tests of its own), and the pane's idle Session to hand
// children to.
func intWorkEpicChildrenServer(t *testing.T, phase work.Phase) (*intWorkFixture, *intWorkPane, app.WorkV2View) {
	t.Helper()
	s, p, feature := intWorkAssignmentServer(t, session.StateIdle)
	ctx := context.Background()
	epic, err := workV2(s.Server).Create(ctx, app.NewWorkV2{ProjectID: "project-1", ProjectPath: feature.Item.ProjectPath,
		Kind: work.KindEpic, Title: "Big rework", Description: "All of it.",
		AcceptanceCriteria: "Every part of the rework is complete.", Actor: "local"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	owned, err := workV2(s.Server).Assign(ctx, epic.Item.ID, app.AssignWorkV2{ExpectedVersion: epic.Item.Version,
		Mode: "existing_session", SessionID: intWorkEpicOwnerConversation, Actor: "local"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if phase != work.PhaseAssigned {
		if err := s.store.Work.Items.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
			prev, err := tx.Items().Item(epic.Item.ID)
			if err != nil {
				return err
			}
			next := prev
			next.Phase = phase
			return tx.Items().PutItem(prev, next, "item.phase_changed", intWorkEpicOwnerConversation, `{}`)
		}); err != nil {
			t.Fatal(err)
		}
	}
	owned, err = workV2(s.Server).Item(ctx, owned.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	return s, p, owned
}

func intWorkAgentPost(t *testing.T, s *intWorkFixture, path, key string, body map[string]any, capability ...string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	if len(capability) > 0 {
		req.Header.Set(httptransport.SquadSessionCapabilityHeader, capability[0])
	}
	s.intWorkAuthorizeMachine(req)
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, req)
	return rec
}

func TestBoundEpicOwnerMustProveItsOwnSquadCapability(t *testing.T) {
	s, _, epic := intWorkEpicChildrenServer(t, work.PhaseImplementing)
	ctx := context.Background()
	launch, err := squadstore.NewLaunch(s.store.DB()).PrepareSquadLaunch(ctx, json.RawMessage(`{"definition_id":"clawdline.persona.product-manager","scope_id":"project-test"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := squadstore.NewLaunch(s.store.DB()).RecordSquadTerminal(ctx, launch.ID, "owner-terminal"); err != nil {
		t.Fatal(err)
	}
	if err := squadstore.NewLaunch(s.store.DB()).BindSquadConversation(ctx, launch.ID, intWorkEpicOwnerConversation); err != nil {
		t.Fatal(err)
	}
	path := "/v1/work/v2/agent/items/" + epic.Item.ID + "/children"
	body := map[string]any{"expected_version": epic.Item.Version, "session_id": intWorkEpicOwnerConversation,
		"kind": "issue", "title": "A child", "description": "One part."}
	if got := intWorkAgentPost(t, s, path, "bound-missing", body); got.Code != http.StatusForbidden || !strings.Contains(got.Body.String(), "session_actor_required") {
		t.Fatalf("missing capability = %d %s", got.Code, got.Body)
	}
	if got := intWorkAgentPost(t, s, path, "bound-wrong", body, "wrong"); got.Code != http.StatusForbidden || !strings.Contains(got.Body.String(), "session_actor_required") {
		t.Fatalf("wrong capability = %d %s", got.Code, got.Body)
	}
	if got := intWorkAgentPost(t, s, path, "bound-valid", body, launch.ActorCapability); got.Code != http.StatusCreated {
		t.Fatalf("bound owner = %d %s", got.Code, got.Body)
	}
}

type intWorkEpicChildAnswer struct {
	Item            intWorkItemWire `json:"item"`
	Assigned        bool            `json:"assigned"`
	AssignmentError *struct {
		Code string `json:"code"`
	} `json:"assignment_error"`
}

// The Epic's owner creates a child assigned to an existing Session: it is
// created with its parent on the wire and the Epic's provenance, handed to
// the pane's Session, which is told the item belongs to the Epic, and a
// replay of the same key answers the same without a second item.
func TestTheEpicsOwnerCreatesAChildAssignedToAnotherSession(t *testing.T) {
	s, p, epic := intWorkEpicChildrenServer(t, work.PhaseImplementing)
	body := map[string]any{"expected_version": epic.Item.Version, "session_id": intWorkEpicOwnerConversation,
		"kind": "feature", "title": "The storage part", "description": "Store it.",
		"acceptance_criteria": "The data survives a restart.", "steps": []string{"schema", "reads"},
		"assign": map[string]any{"mode": "existing_session", "terminal_id": p.s.ID}}
	path := "/v1/work/v2/agent/items/" + epic.Item.ID + "/children"
	rec := intWorkAgentPost(t, s, path, "epic-child-1", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var got intWorkEpicChildAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	it := got.Item
	if !got.Assigned || got.AssignmentError != nil || it.ParentID != epic.Item.ID || it.OwnerSession == nil ||
		*it.OwnerSession != p.s.ConversationID || it.Phase != "assigned" || len(it.Steps) != 2 ||
		it.CreatedBy != work.EpicOwnerActor(intWorkEpicOwnerConversation) || it.CreatedVia == nil ||
		it.CreatedVia.EpicID != epic.Item.ID || it.CreatedVia.Run != "" ||
		it.AcceptanceCriteria != "The data survives a restart." || it.AcceptanceVersion != 1 ||
		it.AcceptanceDigest != work.AcceptanceDigest("The data survives a restart.") {
		t.Fatalf("child answer: %s", rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"parent_id":"`+epic.Item.ID+`"`) {
		t.Fatalf("parent_id is not on the wire: %s", rec.Body)
	}
	sent := p.intWorkDone()
	if len(sent) != 1 || !strings.Contains(sent[0], "part of Epic "+epic.Item.ID) ||
		!strings.Contains(sent[0], "Do not create Board items.") {
		t.Fatalf("the child's owner was told: %v", sent)
	}
	again := intWorkAgentPost(t, s, path, "epic-child-1", body)
	if again.Code != http.StatusCreated || again.Body.String() != rec.Body.String() {
		t.Fatalf("replay: %d %s", again.Code, again.Body)
	}
	items, _, err := s.store.Work.Items.WorkV2Items(context.Background(), "", "", "all", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	children := 0
	for _, i := range items {
		if i.ParentID == epic.Item.ID {
			children++
		}
	}
	if children != 1 {
		t.Fatalf("children after a replay: %d", children)
	}
}

// Without an assignment the child waits unassigned for the person; when the
// assignment fails — here a new Session this machine cannot open — the child
// still exists, unassigned, and the answer names the assignment's code.
func TestAnEpicChildWhoseAssignmentFailsStaysAndSaysSo(t *testing.T) {
	s, _, epic := intWorkEpicChildrenServer(t, work.PhaseImplementing)
	path := "/v1/work/v2/agent/items/" + epic.Item.ID + "/children"
	plain := intWorkAgentPost(t, s, path, "epic-child-plain", map[string]any{"expected_version": epic.Item.Version,
		"session_id": intWorkEpicOwnerConversation, "kind": "issue", "title": "A bug", "description": "Fix it."})
	var got intWorkEpicChildAnswer
	if plain.Code != http.StatusCreated || json.Unmarshal(plain.Body.Bytes(), &got) != nil || got.Assigned ||
		got.AssignmentError != nil || got.Item.OwnerSession != nil || got.Item.Area != "unassigned" {
		t.Fatalf("unassigned child: %d %s", plain.Code, plain.Body)
	}
	fresh, _ := workV2(s.Server).Item(context.Background(), epic.Item.ID)
	failed := intWorkAgentPost(t, s, path, "epic-child-new", map[string]any{"expected_version": fresh.Item.Version,
		"session_id": intWorkEpicOwnerConversation, "kind": "feature", "title": "Another part", "description": "Build it.",
		"acceptance_criteria": "The part is built.",
		"assign":              map[string]any{"mode": "new_session", "assistant": "claude"}})
	got = intWorkEpicChildAnswer{}
	if failed.Code != http.StatusCreated || json.Unmarshal(failed.Body.Bytes(), &got) != nil || got.Assigned ||
		got.AssignmentError == nil || got.AssignmentError.Code != "assignment_failed" || got.Item.OwnerSession != nil ||
		got.Item.ParentID != epic.Item.ID {
		t.Fatalf("failed assignment: %d %s", failed.Code, failed.Body)
	}
	child, err := workV2(s.Server).Item(context.Background(), got.Item.ID)
	if err != nil || len(child.Assignments) != 1 || child.Assignments[0].State != "failed" ||
		child.Assignments[0].HumanActor != work.EpicOwnerActor(intWorkEpicOwnerConversation) {
		t.Fatalf("the failed assignment's record: %+v %v", child.Assignments, err)
	}
	bad := intWorkAgentPost(t, s, path, "epic-child-bad", map[string]any{"expected_version": fresh.Item.Version + 1,
		"session_id": intWorkEpicOwnerConversation, "kind": "feature", "title": "x", "description": "y",
		"assign": map[string]any{"mode": "existing_session"}})
	if bad.Code != http.StatusUnprocessableEntity || !strings.Contains(bad.Body.String(), "invalid_assignment") {
		t.Fatalf("malformed assign: %d %s", bad.Code, bad.Body)
	}
}

// The route refuses everyone but the Epic's owner, an Epic still before its
// plan gate, a parent that is not an Epic, and a child kind that is not a
// Feature or an Issue — each by name, writing nothing.
func TestTheChildrenRouteRefusesByName(t *testing.T) {
	s, _, epic := intWorkEpicChildrenServer(t, work.PhaseImplementing)
	create := func(key, id string, version int64, sessionID, kind string) *httptest.ResponseRecorder {
		return intWorkAgentPost(t, s, "/v1/work/v2/agent/items/"+id+"/children", key, map[string]any{
			"expected_version": version, "session_id": sessionID, "kind": kind, "title": "t", "description": "d"})
	}
	for _, c := range []struct {
		name, sessionID, kind, code string
		status                      int
	}{
		{"another Session", "30000000-0000-4000-8000-000000000003", "feature", "not_epic_owner", http.StatusConflict},
		{"an Epic", intWorkEpicOwnerConversation, "epic", "child_kind_not_allowed", http.StatusUnprocessableEntity},
		{"a Plan", intWorkEpicOwnerConversation, "plan", "child_kind_not_allowed", http.StatusUnprocessableEntity},
	} {
		rec := create("refuse-"+c.name, epic.Item.ID, epic.Item.Version, c.sessionID, c.kind)
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), `"error":"`+c.code+`"`) {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	s2, _, early := intWorkEpicChildrenServer(t, work.PhaseAssigned)
	rec := intWorkAgentPost(t, s2, "/v1/work/v2/agent/items/"+early.Item.ID+"/children", "early", map[string]any{
		"expected_version": early.Item.Version, "session_id": intWorkEpicOwnerConversation, "kind": "feature", "title": "t", "description": "d"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"error":"epic_not_planned"`) {
		t.Errorf("before the plan gate: %d %s", rec.Code, rec.Body)
	}
	feature, err := workV2(s.Server).Create(context.Background(), app.NewWorkV2{ProjectID: "project-1",
		ProjectPath: epic.Item.ProjectPath, Kind: work.KindFeature, Title: "Loose", Description: "Not an Epic.",
		AcceptanceCriteria: "The loose feature is complete.", Actor: "local"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	owned, err := workV2(s.Server).Assign(context.Background(), feature.Item.ID, app.AssignWorkV2{ExpectedVersion: feature.Item.Version,
		Mode: "existing_session", SessionID: intWorkEpicOwnerConversation, Actor: "local"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec = create("not-an-epic", feature.Item.ID, owned.Item.Version, intWorkEpicOwnerConversation, "feature")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"error":"parent_not_epic"`) {
		t.Errorf("a Feature as the parent: %d %s", rec.Code, rec.Body)
	}
	items, _, err := s.store.Work.Items.WorkV2Items(context.Background(), "", "", "all", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range items {
		if i.ParentID != "" {
			t.Fatalf("a refused create wrote %+v", i)
		}
	}
}

// The Epic's owner moves an existing child to a Session; another Session
// cannot, and an item that is no Epic's child is refused not_epic_child.
func TestTheEpicsOwnerAssignsAnExistingChild(t *testing.T) {
	s, p, epic := intWorkEpicChildrenServer(t, work.PhaseImplementing)
	created := intWorkAgentPost(t, s, "/v1/work/v2/agent/items/"+epic.Item.ID+"/children", "child-to-assign", map[string]any{
		"expected_version": epic.Item.Version, "session_id": intWorkEpicOwnerConversation, "kind": "issue", "title": "t", "description": "d"})
	var got intWorkEpicChildAnswer
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &got) != nil {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	assign := func(key, id, sessionID string, version int64) *httptest.ResponseRecorder {
		return intWorkAgentPost(t, s, "/v1/work/v2/agent/items/"+id+"/assign", key, map[string]any{"expected_version": version,
			"session_id": sessionID, "mode": "existing_session", "terminal_id": p.s.ID})
	}
	rec := assign("assign-other", got.Item.ID, "30000000-0000-4000-8000-000000000003", got.Item.Version)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"error":"not_epic_owner"`) {
		t.Fatalf("another Session: %d %s", rec.Code, rec.Body)
	}
	rec = assign("assign-owner", got.Item.ID, intWorkEpicOwnerConversation, got.Item.Version)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"owner_session":"`+p.s.ConversationID+`"`) {
		t.Fatalf("the owner: %d %s", rec.Code, rec.Body)
	}
	feature, err := workV2(s.Server).Create(context.Background(), app.NewWorkV2{ProjectID: "project-1",
		ProjectPath: epic.Item.ProjectPath, Kind: work.KindFeature, Title: "Loose", Description: "Nobody's child.",
		AcceptanceCriteria: "The loose feature is complete.", Actor: "local"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec = assign("assign-loose", feature.Item.ID, intWorkEpicOwnerConversation, feature.Item.Version)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"error":"not_epic_child"`) {
		t.Fatalf("an item with no parent: %d %s", rec.Code, rec.Body)
	}
}
