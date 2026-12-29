package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// intWorkPersonItem is an unassigned item the person created on the Board.
func intWorkPersonItem(t *testing.T, s *intWorkFixture, project, kind, key string) intWorkItemWire {
	t.Helper()
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, intWorkPersonRequest(http.MethodPost, "/v1/work/v2/items",
		`{"project_id":"`+project+`","kind":"`+kind+`","title":"Tidy the notes","description":"Tidy them.",`+
			`"acceptance_criteria":"The notes are tidy."}`, key))
	if rec.Code != http.StatusCreated {
		t.Fatalf("person item: %d %s", rec.Code, rec.Body)
	}
	return intWorkItemAnswer(t, rec)
}

func intWorkItemAnswer(t *testing.T, rec *httptest.ResponseRecorder) intWorkItemWire {
	t.Helper()
	var got struct {
		Item intWorkItemWire `json:"item"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return got.Item
}

func intWorkClaimBody(session, run string, version int64) string {
	b, _ := json.Marshal(map[string]any{"expected_version": version, "session_id": session,
		"via": map[string]string{"run": run}})
	return string(b)
}

func intWorkClaim(s *intWorkFixture, id, body, key string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items/"+id+"/claim", body, key))
	return rec
}

func intWorkReadItem(t *testing.T, s *intWorkFixture, id string) intWorkItemWire {
	t.Helper()
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, httptest.NewRequest(http.MethodGet, "/v1/work/v2/items/"+id, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("read: %d %s", rec.Code, rec.Body)
	}
	return intWorkItemAnswer(t, rec)
}

func TestASessionClaimsAnItemOnThePersonsMessageAsIfThePersonAssignedIt(t *testing.T) {
	s, p, project := intWorkSessionItemServer(t)
	item := intWorkPersonItem(t, s, project, "feature", "person-item")
	run := intWorkIssueTestRun(t, s, p, "Please take the notes item on the Board")
	body := intWorkClaimBody(p.s.ConversationID, run, item.Version)

	rec := intWorkClaim(s, item.ID, body, "claim-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("claim: %d %s", rec.Code, rec.Body)
	}
	got := intWorkReadItem(t, s, item.ID)
	if got.Phase != "assigned" || got.OwnerSession == nil || *got.OwnerSession != p.s.ConversationID ||
		got.Version != item.Version+1 || len(got.Assignments) != 1 {
		t.Fatalf("item: %+v", got)
	}
	a := got.Assignments[0]
	if a.Mode != "existing_session" || a.State != "active" || a.SessionID != p.s.ConversationID ||
		a.TerminalID != p.s.ID || a.Assistant != string(p.s.Assistant) {
		t.Fatalf("assignment: %+v", a)
	}
	if a.ClaimedVia == nil || a.ClaimedVia.Run != run || a.ClaimedVia.SessionID != p.s.ConversationID ||
		a.ClaimedVia.At == 0 || a.ClaimedVia.Excerpt != "Please take the notes item on the Board" {
		t.Fatalf("claimed_via: %+v", a.ClaimedVia)
	}
	var assigned *intWorkEventWire
	for n := range got.Events {
		if got.Events[n].Kind == "item.assigned" {
			assigned = &got.Events[n]
		}
	}
	if assigned == nil || assigned.Actor != work.ActorViaSession+run {
		t.Fatalf("history: %+v", got.Events)
	}
	var fields map[string]any
	if err := json.Unmarshal(assigned.Payload, &fields); err != nil || fields["via_run"] != run ||
		fields["claimed"] != true || fields["session_id"] != p.s.ConversationID ||
		fields["excerpt"] != "Please take the notes item on the Board" {
		t.Fatalf("history payload: %s", assigned.Payload)
	}
	if got.ClaimedVia == nil || got.ClaimedVia.Run != run || got.ClaimedVia.Excerpt != a.ClaimedVia.Excerpt {
		t.Fatalf("item claimed_via: %+v", got.ClaimedVia)
	}
	// The Board's page of cards, which carries no assignments, says it too.
	list := httptest.NewRecorder()
	s.intWorkServe(list, httptest.NewRequest(http.MethodGet, "/v1/work/v2/items?status=open", nil))
	if list.Code != http.StatusOK || strings.Count(list.Body.String(), `"claimed_via":{"run":"`+run+`"`) != 1 {
		t.Fatalf("list: %d %s", list.Code, list.Body)
	}
	// The Session asked for it: nothing is typed into its terminal.
	if effects := p.intWorkDone(); len(effects) != 0 {
		t.Fatalf("the route typed into the Session: %v", effects)
	}

	// The same key and body answer what was stored; another body is refused.
	replay := intWorkClaim(s, item.ID, body, "claim-1")
	if replay.Code != http.StatusOK || replay.Body.String() != rec.Body.String() ||
		replay.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d %s", replay.Code, replay.Body)
	}
	if reused := intWorkClaim(s, item.ID, intWorkClaimBody(p.s.ConversationID, run, 99), "claim-1"); reused.Code == http.StatusOK {
		t.Fatalf("a reused key wrote: %d %s", reused.Code, reused.Body)
	}
	// A second claim of an item already held is refused by name.
	again := intWorkClaim(s, item.ID, intWorkClaimBody(p.s.ConversationID, run, got.Version), "claim-2")
	if again.Code != http.StatusConflict || intWorkCodeOf(t, again) != "item_assigned" {
		t.Fatalf("again: %d %s", again.Code, again.Body)
	}

	// A person's own assignment carries no claim.
	mine := intWorkPersonItem(t, s, project, "issue", "person-item-2")
	assign := httptest.NewRecorder()
	s.intWorkServe(assign, intWorkPersonRequest(http.MethodPost, "/v1/work/v2/items/"+mine.ID+"/assign",
		fmt.Sprintf(`{"expected_version":%d,"mode":"existing_session","terminal_id":"%s"}`, mine.Version, p.s.ID), "person-assign"))
	if assign.Code != http.StatusOK || strings.Contains(assign.Body.String(), "claimed_via") {
		t.Fatalf("person assign: %d %s", assign.Code, assign.Body)
	}
	if list := intWorkReadItem(t, s, mine.ID); list.ClaimedVia != nil {
		t.Fatalf("a person's assignment reads as a claim: %+v", list.ClaimedVia)
	}
}

func TestASessionConvertsAndClaimsAPlanInOneWrite(t *testing.T) {
	for _, kind := range []string{"feature", "issue", "epic", "refactor"} {
		t.Run(kind, func(t *testing.T) {
			s, p, project := intWorkSessionItemServer(t)
			plan := intWorkPersonItem(t, s, project, "plan", "person-plan")
			run := intWorkIssueTestRun(t, s, p, "Please take this Plan")
			body := fmt.Sprintf(`{"expected_version":%d,"session_id":%q,"via":{"run":%q},"kind":%q}`,
				plan.Version, p.s.ConversationID, run, kind)
			rec := intWorkClaim(s, plan.ID, body, "convert-claim-"+kind)
			if rec.Code != http.StatusOK {
				t.Fatalf("claim: %d %s", rec.Code, rec.Body)
			}
			got := intWorkReadItem(t, s, plan.ID)
			if got.Kind != kind || got.Phase != "assigned" || got.OwnerSession == nil ||
				*got.OwnerSession != p.s.ConversationID || got.Version != plan.Version+2 || len(got.Assignments) != 1 {
				t.Fatalf("converted claim: %+v", got)
			}
			if len(got.Events) < 3 || got.Events[len(got.Events)-2].Kind != "item.converted" ||
				got.Events[len(got.Events)-1].Kind != "item.assigned" {
				t.Fatalf("history: %+v", got.Events)
			}
			replay := intWorkClaim(s, plan.ID, body, "convert-claim-"+kind)
			if replay.Code != http.StatusOK || replay.Body.String() != rec.Body.String() {
				t.Fatalf("replay: %d %s", replay.Code, replay.Body)
			}
		})
	}
}

func TestAFailedPlanClaimLeavesThePlanUnconverted(t *testing.T) {
	s, p, project := intWorkSessionItemServer(t)
	plan := intWorkPersonItem(t, s, project, "plan", "person-plan")
	run := intWorkIssueTestRun(t, s, p, "Please take this Plan")
	for _, kind := range []string{"plan", "bogus"} {
		body := fmt.Sprintf(`{"expected_version":%d,"session_id":%q,"via":{"run":%q},"kind":%q}`,
			plan.Version, p.s.ConversationID, run, kind)
		rec := intWorkClaim(s, plan.ID, body, "invalid-plan-claim-"+kind)
		if rec.Code != http.StatusConflict || intWorkCodeOf(t, rec) != "conversion_kind_not_executable" {
			t.Fatalf("%s: %d %s", kind, rec.Code, rec.Body)
		}
	}
	got := intWorkReadItem(t, s, plan.ID)
	if got.Kind != "plan" || got.Version != plan.Version || got.OwnerSession != nil || len(got.Assignments) != 0 {
		t.Fatalf("failed claim changed plan: %+v", got)
	}
}

// The person's route stays the person's: a Session calling it is refused
// whether or not it holds a run.
func TestThePersonsAssignRouteStillRefusesASession(t *testing.T) {
	s, p, project := intWorkSessionItemServer(t)
	item := intWorkPersonItem(t, s, project, "feature", "person-item")
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/items/"+item.ID+"/assign",
		fmt.Sprintf(`{"expected_version":%d,"mode":"existing_session","terminal_id":"%s"}`, item.Version, p.s.ID), "session-assign"))
	if rec.Code != http.StatusForbidden || intWorkCodeOf(t, rec) != "session_cannot_create_item" {
		t.Fatalf("session on the person route: %d %s", rec.Code, rec.Body)
	}
	if got := intWorkReadItem(t, s, item.ID); got.OwnerSession != nil || len(got.Assignments) != 0 {
		t.Fatalf("the refusal assigned: %+v", got)
	}
}

func TestASessionsClaimIsRefusedByNameAndWritesNothing(t *testing.T) {
	s, p, project := intWorkSessionItemServer(t)
	item := intWorkPersonItem(t, s, project, "feature", "person-item")
	plan := intWorkPersonItem(t, s, project, "plan", "person-plan")
	cancelled := intWorkPersonItem(t, s, project, "issue", "person-cancelled")
	if _, err := workV2(s.Server).Cancel(context.Background(), cancelled.ID, cancelled.Version, "person", "not needed", nil); err != nil {
		t.Fatal(err)
	}
	cancelled = intWorkReadItem(t, s, cancelled.ID)
	var elsewhere work.ItemV2
	if err := s.store.Work.Items.WriteWorkV2(context.Background(), func(tx *store.WorkV2Tx) error {
		now := time.Now()
		elsewhere = work.ItemV2{ID: "20000000-0000-4000-8000-00000000e15e", ProjectID: "other", ProjectPath: "/elsewhere",
			Kind: work.KindFeature, Title: "Elsewhere", Description: "Elsewhere.", Phase: work.PhaseCreated,
			DeploymentPolicy: work.DeployAgentDecides, CreatedBy: "person", CreatedAt: now, UpdatedAt: now, Cycle: 1, Version: 1}
		return tx.Items().CreateItem(elsewhere, "person", "{}")
	}); err != nil {
		t.Fatal(err)
	}
	mine := intWorkIssueTestRun(t, s, p, "take that item")
	other, err := runs(s.Server).Issue(context.Background(), session.Session{ID: "pane-9",
		ConversationID: "10000000-0000-4000-8000-000000000009"}, "local", "not to you")
	if err != nil {
		t.Fatal(err)
	}
	me := p.s.ConversationID
	for _, c := range []struct {
		name, id, body string
		status         int
		code           string
	}{
		{"no run", item.ID, intWorkClaimBody(me, "", item.Version), http.StatusForbidden, "run_unknown"},
		{"unknown run", item.ID, intWorkClaimBody(me, "0f0f0f0f-0000-4000-8000-000000000001", item.Version),
			http.StatusForbidden, "run_unknown"},
		{"another Session's run", item.ID, intWorkClaimBody(me, other.ID, item.Version), http.StatusForbidden, "run_other_session"},
		{"no live Session", item.ID, intWorkClaimBody("10000000-0000-4000-8000-000000000999", mine, item.Version),
			http.StatusNotFound, "session_not_found"},
		{"planning kind", plan.ID, intWorkClaimBody(me, mine, plan.Version), http.StatusConflict, "planning_not_assignable"},
		{"terminal item", cancelled.ID, intWorkClaimBody(me, mine, cancelled.Version), http.StatusConflict, "item_terminal"},
		{"stale version", item.ID, intWorkClaimBody(me, mine, item.Version+7), http.StatusConflict, "version_conflict"},
		{"no such item", "20000000-0000-4000-8000-0000000000ff", intWorkClaimBody(me, mine, 1), http.StatusNotFound, "work_not_found"},
	} {
		rec := intWorkClaim(s, c.id, c.body, "refused-"+c.name)
		if rec.Code != c.status || intWorkCodeOf(t, rec) != c.code {
			t.Fatalf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	// A person's device is not a Session.
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, intWorkPersonRequest(http.MethodPost, "/v1/work/v2/agent/items/"+item.ID+"/claim",
		intWorkClaimBody(me, mine, item.Version), "person-on-agent"))
	if rec.Code != http.StatusUnauthorized || intWorkCodeOf(t, rec) != "machine_required" {
		t.Fatalf("person: %d %s", rec.Code, rec.Body)
	}
	// Without a key nothing is written.
	if rec := intWorkClaim(s, item.ID, intWorkClaimBody(me, mine, item.Version), ""); rec.Code == http.StatusOK {
		t.Fatalf("no key: %d %s", rec.Code, rec.Body)
	}
	for _, id := range []string{item.ID, plan.ID, cancelled.ID} {
		if got := intWorkReadItem(t, s, id); got.OwnerSession != nil || len(got.Assignments) != 0 {
			t.Fatalf("a refusal assigned %s: %+v", id, got)
		}
	}
	// Claiming an item from another Project succeeds.
	if rec := intWorkClaim(s, elsewhere.ID, intWorkClaimBody(me, mine, 1), "cross-project-claim"); rec.Code != http.StatusOK {
		t.Fatalf("cross-project claim: %d %s", rec.Code, rec.Body)
	}
	// A refused claim released its key: the same key claims once the cause is gone.
	if rec := intWorkClaim(s, item.ID, intWorkClaimBody(me, mine, item.Version), "refused-stale version"); rec.Code != http.StatusOK {
		t.Fatalf("retry after refusal: %d %s", rec.Code, rec.Body)
	}
}

func TestAnExpiredRunOrAChildClaimsNothing(t *testing.T) {
	s, p, project := intWorkSessionItemServer(t)
	item := intWorkPersonItem(t, s, project, "feature", "person-item")
	at := time.Now().Add(-work.RelayWindow - time.Minute)
	old := runs(s.Server)
	old.Now = func() time.Time { return at }
	expired := intWorkIssueTestRun(t, s, p, "yesterday")
	old.Now = nil
	if rec := intWorkClaim(s, item.ID, intWorkClaimBody(p.s.ConversationID, expired, item.Version), "expired"); rec.Code != http.StatusForbidden ||
		intWorkCodeOf(t, rec) != "run_expired" {
		t.Fatalf("expired: %d %s", rec.Code, rec.Body)
	}

	r := brokerstate.Record{ID: "7a5c0000-0000-4000-8000-000000000003", Kind: "custom", Title: "child",
		Assistant: "claude", State: model.StateBriefed, CreatedAt: time.Now(),
		ChildTerminalID: p.s.ID, ChildBackend: "tmux", SpawnedAt: time.Now()}
	body, _ := json.Marshal(r)
	if _, err := s.store.Tasks.Broker.CreateBrokerTask(context.Background(), ledger.BrokerRow{ID: r.ID, Project: "/p",
		Assistant: "claude", State: string(r.State), CreatedAt: r.CreatedAt, SecretHash: "h", Record: body}, nil); err != nil {
		t.Fatal(err)
	}
	fresh := intWorkIssueTestRun(t, s, p, "today")
	if rec := intWorkClaim(s, item.ID, intWorkClaimBody(p.s.ConversationID, fresh, item.Version), "child"); rec.Code != http.StatusConflict ||
		intWorkCodeOf(t, rec) != "child_session" {
		t.Fatalf("child: %d %s", rec.Code, rec.Body)
	}
	if got := intWorkReadItem(t, s, item.ID); got.OwnerSession != nil || len(got.Assignments) != 0 {
		t.Fatalf("a refusal assigned: %+v", got)
	}
}

// One message backs five claims, and the sixth is refused with nothing written.
func TestOneMessageBacksAtMostFiveClaims(t *testing.T) {
	s, p, project := intWorkSessionItemServer(t)
	run := intWorkIssueTestRun(t, s, p, "take these")
	for i := 0; i < 5; i++ {
		item := intWorkPersonItem(t, s, project, "issue", fmt.Sprintf("item-%d", i))
		if rec := intWorkClaim(s, item.ID, intWorkClaimBody(p.s.ConversationID, run, item.Version), fmt.Sprintf("claim-%d", i)); rec.Code != http.StatusOK {
			t.Fatalf("claim %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	sixth := intWorkPersonItem(t, s, project, "issue", "item-6")
	rec := intWorkClaim(s, sixth.ID, intWorkClaimBody(p.s.ConversationID, run, sixth.Version), "claim-6")
	if rec.Code != http.StatusTooManyRequests || intWorkCodeOf(t, rec) != "run_claims_exhausted" {
		t.Fatalf("sixth: %d %s", rec.Code, rec.Body)
	}
	if got := intWorkReadItem(t, s, sixth.ID); got.OwnerSession != nil || len(got.Assignments) != 0 {
		t.Fatalf("the sixth claim assigned: %+v", got)
	}
	// Another message has its own budget.
	next := intWorkIssueTestRun(t, s, p, "and this one")
	if rec := intWorkClaim(s, sixth.ID, intWorkClaimBody(p.s.ConversationID, next, sixth.Version), "claim-7"); rec.Code != http.StatusOK {
		t.Fatalf("next message: %d %s", rec.Code, rec.Body)
	}
}

// An Epic is claimed like a Feature, and then its owner cannot start
// implementing it until a reviewed plan is on the item.
func TestASessionClaimsAnEpicAndMustPlanItBeforeImplementing(t *testing.T) {
	s, p, project := intWorkSessionItemServer(t)
	epic := intWorkPersonItem(t, s, project, "epic", "person-epic")
	if epic.Area != "unassigned" {
		t.Fatalf("a new Epic is in %q", epic.Area)
	}
	run := intWorkIssueTestRun(t, s, p, "Please take the Epic")
	if rec := intWorkClaim(s, epic.ID, intWorkClaimBody(p.s.ConversationID, run, epic.Version), "claim-epic"); rec.Code != http.StatusOK {
		t.Fatalf("claim: %d %s", rec.Code, rec.Body)
	}
	got := intWorkReadItem(t, s, epic.ID)
	if got.Phase != "assigned" || got.OwnerSession == nil || *got.OwnerSession != p.s.ConversationID {
		t.Fatalf("claimed Epic: %+v", got)
	}
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items/"+epic.ID+"/phase",
		fmt.Sprintf(`{"expected_version":%d,"session_id":"%s","next":"implementing"}`, got.Version, p.s.ConversationID),
		"epic-implementing"))
	if rec.Code != http.StatusConflict || intWorkCodeOf(t, rec) != "epic_plan_required" {
		t.Fatalf("implementing an unplanned Epic: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items/"+epic.ID+"/documents",
		fmt.Sprintf(`{"expected_version":%d,"session_id":"%s","role":"plan","title":"Plan","body":"Do it in three steps."}`,
			got.Version, p.s.ConversationID), "epic-plan"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("plan: %d %s", rec.Code, rec.Body)
	}
	got = intWorkItemAnswer(t, rec)
	rec = httptest.NewRecorder()
	s.intWorkServe(rec, s.intWorkAgentRequest(http.MethodPost, "/v1/work/v2/agent/items/"+epic.ID+"/documents",
		fmt.Sprintf(`{"expected_version":%d,"session_id":"%s","role":"plan_review","title":"Review","body":"Fine.","reference":"%s"}`,
			got.Version, p.s.ConversationID, "7e000000-0000-4000-8000-000000000999"), "epic-review"))
	if rec.Code != http.StatusUnprocessableEntity || intWorkCodeOf(t, rec) != "plan_review_task_unknown" {
		t.Fatalf("review naming no task: %d %s", rec.Code, rec.Body)
	}
}
