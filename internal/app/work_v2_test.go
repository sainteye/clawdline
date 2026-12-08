package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func TestDirectSessionLandingClosesAndRemainsInRecentHistory(t *testing.T) {
	w := newWorkV2Test(t)
	v := createWorkV2Test(t, w, work.KindIssue)
	owned, err := w.Assign(context.Background(), v.Item.ID, AssignWorkV2{ExpectedVersion: v.Item.Version,
		Mode: "existing_session", SessionID: "session-a", TerminalID: "terminal-a", Actor: "local"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	advance := func(next work.Phase, verification string, landing *VerifiedLandingV2, deployment string) {
		t.Helper()
		var effects []ledger.Effect
		if next == work.PhaseDone {
			effects = []ledger.Effect{{Kind: "work.item.completed.push", Subject: v.Item.ID,
				Payload: []byte(`{"work_id":"` + v.Item.ID + `","title":"Board item completed","body":"Owned work","tag":"work-item-` + v.Item.ID + `"}`)}}
		}
		owned, err = w.Advance(context.Background(), v.Item.ID, AdvanceWorkV2{ExpectedVersion: owned.Item.Version,
			SessionID: "session-a", Next: next, Verification: verification, Landing: landing,
			Deployment: deployment, Actor: "session-a", Effects: effects}, nil)
		if err != nil {
			t.Fatalf("advance to %s: %v", next, err)
		}
	}
	advance(work.PhaseImplementing, "", nil, "")
	advance(work.PhaseVerifying, "", nil, "")
	advance(work.PhaseMerging, "tests passed", nil, "")
	landing := &VerifiedLandingV2{Commit: strings.Repeat("a", 40), Target: "main",
		TargetCommit: strings.Repeat("b", 40), Remote: "origin", RemoteCommit: strings.Repeat("c", 40)}
	advance(work.PhaseDeploying, "", landing, "")
	advance(work.PhaseDone, "", nil, "production deployment receipt")
	if owned.Item.OwnerSession != "" || !owned.Item.Phase.Terminal() {
		t.Fatalf("completion did not release ownership: %+v", owned.Item)
	}
	if owned.Item.ClosedAt.IsZero() || len(owned.EffectIDs) != 1 {
		t.Fatalf("completion time/effect: %+v", owned)
	}
	effects, err := workV2Store(t, w).Tasks.Outbox.Effects(context.Background(), "work.item.completed.push", v.Item.ID)
	if err != nil || len(effects) != 1 || effects[0].State != ledger.EffectPending {
		t.Fatalf("completion push was not recorded with the item: %+v %v", effects, err)
	}
	recent, truncated, err := w.RecentlyCompleted(context.Background(), "session-a")
	if err != nil || truncated || len(recent) != 1 || recent[0].Item.ID != v.Item.ID {
		t.Fatalf("recent completion: %+v %v %v", recent, truncated, err)
	}
	full, err := w.Item(context.Background(), v.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The verified landing is retained as the broker's record, which the
	// deploying event names by id.
	if len(full.Landings) != 1 || full.Landings[0].Source != LandingSourceRoot || full.Landings[0].Commit != landing.Commit {
		t.Fatalf("verified landing was not retained: %+v", full.Landings)
	}
	found := false
	for _, event := range full.Events {
		if event.Kind == "item.phase_changed" && strings.Contains(event.Payload, `"landing_id":"`+full.Landings[0].ID+`"`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("the deploying event does not name the landing: %+v", full.Events)
	}
}

func TestTheCompletingAgentCanRetractAMistakenCompletion(t *testing.T) {
	w := newWorkV2Test(t)
	w.GateSettings = func(context.Context) (WorkV2GateSettings, error) {
		return WorkV2GateSettings{Planning: true, Verify: true}, nil
	}
	invalidated := 0
	w.VerificationInvalidator = func(_ *store.WorkV2Tx, _, _ work.ItemV2, reason string) error {
		if reason != "completion_retracted" {
			t.Fatalf("invalidation reason = %q", reason)
		}
		invalidated++
		return nil
	}
	w.VerificationAuthorizer = func(_ *store.WorkV2Tx, _ work.ItemV2) error { return nil }
	v := createWorkV2Test(t, w, work.KindIssue)
	owned, err := w.Assign(context.Background(), v.Item.ID, AssignWorkV2{ExpectedVersion: v.Item.Version,
		Mode: "existing_session", SessionID: "session-a", TerminalID: "terminal-a", Assistant: "codex",
		Model: "default", Actor: "local", CycleBaseCommit: strings.Repeat("0", 40)}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	advance := func(next work.Phase, verification string, landing *VerifiedLandingV2, deployment string) {
		t.Helper()
		owned, err = w.Advance(context.Background(), v.Item.ID, AdvanceWorkV2{ExpectedVersion: owned.Item.Version,
			SessionID: "session-a", Next: next, Verification: verification, Landing: landing,
			Deployment: deployment, Actor: "session-a"}, nil)
		if err != nil {
			t.Fatalf("advance to %s: %v", next, err)
		}
	}
	advance(work.PhaseImplementing, "", nil, "")
	var due ledger.WorkGateDue
	owned, due = enterVerificationForTest(t, w, owned)
	owned = passVerificationForTest(t, w, due)
	advance(work.PhaseMerging, "tests passed", nil, "")
	advance(work.PhaseDeploying, "", &VerifiedLandingV2{Commit: due.Round.Candidate.Commit, Target: "main",
		TargetCommit: strings.Repeat("b", 40), Remote: "origin", RemoteCommit: strings.Repeat("c", 40)}, "")
	advance(work.PhaseDone, "", nil, "production deployment receipt")

	if _, err := w.ReopenIncomplete(context.Background(), v.Item.ID, AgentReopenWorkV2{
		ExpectedVersion: owned.Item.Version, SessionID: "session-a", Reason: " ",
	}, nil); err == nil || !strings.Contains(err.Error(), "reason_required") {
		t.Fatalf("reasonless completion correction = %v", err)
	}
	if _, err := w.ReopenIncomplete(context.Background(), v.Item.ID, AgentReopenWorkV2{
		ExpectedVersion: owned.Item.Version, SessionID: "session-a",
		Reason: strings.Repeat("x", workV2CompletionReasonLimit+1),
	}, nil); err == nil || !strings.Contains(err.Error(), "reason_too_large") {
		t.Fatalf("oversize completion correction = %v", err)
	}
	if _, err := w.ReopenIncomplete(context.Background(), v.Item.ID, AgentReopenWorkV2{
		ExpectedVersion: owned.Item.Version, SessionID: "session-b", Reason: "The reported behavior still fails.",
	}, nil); err == nil || !strings.Contains(err.Error(), "not_completing_session") {
		t.Fatalf("another Session reopened the completion: %v", err)
	}
	reopened, err := w.ReopenIncomplete(context.Background(), v.Item.ID, AgentReopenWorkV2{
		ExpectedVersion: owned.Item.Version, SessionID: "session-a", Reason: "The reported behavior still fails.",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Item.Phase != work.PhaseImplementing || reopened.Item.OwnerSession != "session-a" ||
		reopened.Item.Cycle != 2 || !reopened.Item.ClosedAt.IsZero() || !reopened.Item.HasGateSnapshot() ||
		reopened.Item.GateSnapshotCycle != 2 || !reopened.Item.PlanningGate || !reopened.Item.VerifyGate || invalidated != 1 {
		t.Fatalf("reopened item = %+v", reopened.Item)
	}
	full, err := w.Item(context.Background(), v.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	active := 0
	for _, assignment := range full.Assignments {
		if assignment.State == "active" {
			active++
			if assignment.SessionID != "session-a" || assignment.TerminalID != "terminal-a" || assignment.Assistant != "codex" {
				t.Fatalf("replacement assignment = %+v", assignment)
			}
		}
	}
	if len(full.Assignments) != 2 || active != 1 {
		t.Fatalf("assignment history = %+v", full.Assignments)
	}
	found := false
	for _, event := range full.Events {
		if event.Kind == "item.completion_retracted" && strings.Contains(event.Payload, "reported behavior still fails") {
			found = true
		}
	}
	if !found {
		t.Fatalf("completion correction event = %+v", full.Events)
	}
}

func TestAnAgentCannotReverseThePersonsCancellation(t *testing.T) {
	w := newWorkV2Test(t)
	v := createWorkV2Test(t, w, work.KindFeature)
	owned, err := w.Assign(context.Background(), v.Item.ID, AssignWorkV2{ExpectedVersion: v.Item.Version,
		Mode: "existing_session", SessionID: "session-a", TerminalID: "terminal-a", Actor: "local"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := w.Cancel(context.Background(), v.Item.ID, owned.Item.Version, "local", "The person stopped the work.", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.ReopenIncomplete(context.Background(), v.Item.ID, AgentReopenWorkV2{
		ExpectedVersion: cancelled.Item.Version, SessionID: "session-a", Reason: "I want to continue.",
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "item_not_done") {
		t.Fatalf("Agent reversed cancellation: %v", err)
	}
}

func newWorkV2Test(t *testing.T) *WorkSystemV2 {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	w := NewWorkSystemV2WithRepository(newTestWorkV2Repository(st))
	w.Now = func() time.Time { return time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC) }
	// Most pre-gate lifecycle tests isolate their own contract. Tests of the
	// planning/snapshot matrix set GateSettings explicitly.
	w.GateSettings = func(context.Context) (WorkV2GateSettings, error) { return WorkV2GateSettings{}, nil }
	return w
}

func createWorkV2Test(t *testing.T, w *WorkSystemV2, kind work.Kind) WorkV2View {
	t.Helper()
	v, err := w.Create(context.Background(), NewWorkV2{ProjectID: "p", ProjectPath: "/p", Kind: kind,
		Title: "Owned work", Description: "A complete description",
		AcceptanceCriteria: "The described outcome is observable and the focused checks pass.", Actor: "local"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestWorkV2ReusesAnIdenticalPristineCreate(t *testing.T) {
	w := newWorkV2Test(t)
	request := NewWorkV2{ProjectID: "p", ProjectPath: "/p", Kind: work.KindIssue,
		Title: "One user decision", Description: "Do not turn an uncertain reply into a second card",
		DeploymentPolicy: work.DeployAgentDecides, Actor: "device-a"}
	first, err := w.Create(context.Background(), request, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Actor = "device-b"
	retried, err := w.Create(context.Background(), request, nil)
	if err != nil {
		t.Fatal(err)
	}
	if retried.Item.ID != first.Item.ID {
		t.Fatalf("an identical pristine retry created %q after %q", retried.Item.ID, first.Item.ID)
	}
	items, _, err := w.List(context.Background(), "p", "", "all", "")
	if err != nil || len(items) != 1 {
		t.Fatalf("items=%+v err=%v", items, err)
	}
	events, err := w.Store.WorkV2Events(context.Background(), first.Item.ID, 0, 10)
	if err != nil || len(events) != 1 || events[0].Kind != "item.created" {
		t.Fatalf("events=%+v err=%v", events, err)
	}

	request.Description = "A genuinely different decision"
	different, err := w.Create(context.Background(), request, nil)
	if err != nil {
		t.Fatal(err)
	}
	if different.Item.ID == first.Item.ID {
		t.Fatal("different content was folded into the earlier item")
	}
}

func TestWorkV2KeepsHumanAndAgentAuthoritiesSeparate(t *testing.T) {
	w := newWorkV2Test(t)
	v := createWorkV2Test(t, w, work.KindFeature)
	assigned, err := w.Assign(context.Background(), v.Item.ID, AssignWorkV2{ExpectedVersion: v.Item.Version,
		Mode: "existing_session", SessionID: "session-a", TerminalID: "terminal-a", Actor: "local"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	title := "Agent refined title"
	if _, err := w.Edit(context.Background(), v.Item.ID, EditWorkV2{ExpectedVersion: assigned.Item.Version,
		Title: &title, Actor: "", OwnerSession: ""}, nil); workErrorCode(t, err) != "session_required" {
		t.Fatalf("an agent edit that names no Session: %v", err)
	}
	// Any Session may edit an open item; the owner stays the assignment.
	edited, err := w.Edit(context.Background(), v.Item.ID, EditWorkV2{ExpectedVersion: assigned.Item.Version,
		Title: &title, Actor: "session-b", OwnerSession: "session-b"}, nil)
	if err != nil || edited.Item.Title != title || edited.Item.OwnerSession != "session-a" {
		t.Fatalf("another Session's edit: %+v %v", edited, err)
	}
	cancelled, err := w.Cancel(context.Background(), v.Item.ID, edited.Item.Version, "local", "no longer wanted", nil)
	if err != nil {
		t.Fatal(err)
	}
	again := "After closing"
	if _, err := w.Edit(context.Background(), v.Item.ID, EditWorkV2{ExpectedVersion: cancelled.Item.Version,
		Title: &again, Actor: "session-a", OwnerSession: "session-a"}, nil); workErrorCode(t, err) != "item_terminal" {
		t.Fatalf("an agent edited a closed item: %v", err)
	}
	// A person's edit is not an agent write and keeps its own rules.
	if _, err := w.Edit(context.Background(), v.Item.ID, EditWorkV2{ExpectedVersion: cancelled.Item.Version,
		Title: &again, Actor: "local", Person: true}, nil); err != nil {
		t.Fatalf("the person's edit of a closed item: %v", err)
	}
}

func TestAssignmentSeedsDescriptionStepsAndDoneWaitsForTheirReceipts(t *testing.T) {
	w := newWorkV2Test(t)
	v, err := w.Create(context.Background(), NewWorkV2{ProjectID: "p", ProjectPath: "/p", Kind: work.KindFeature,
		Title: "Ship the grouped change", Description: "Context for the owner.\n\n1. Fix the create spacing\n2. Keep the Session menu visible\n3. Guard completion with the generated TODOs",
		AcceptanceCriteria: "All three listed changes are present.", Actor: "local"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	owned, err := w.Assign(context.Background(), v.Item.ID, AssignWorkV2{ExpectedVersion: v.Item.Version,
		Mode: "existing_session", SessionID: "session-a", TerminalID: "terminal-a", Actor: "local"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(owned.Steps) != 3 || owned.Steps[0].Title != "Fix the create spacing" || owned.Steps[0].CreatedBy != "session-a" {
		t.Fatalf("seeded steps: %+v", owned.Steps)
	}
	steps := owned.Steps
	advance := func(next work.Phase, verification string, landing *VerifiedLandingV2, noDeployment string) {
		t.Helper()
		owned, err = w.Advance(context.Background(), v.Item.ID, AdvanceWorkV2{ExpectedVersion: owned.Item.Version,
			SessionID: "session-a", Next: next, Verification: verification, Landing: landing,
			NoDeploymentReason: noDeployment, Actor: "session-a"}, nil)
		if err != nil {
			t.Fatalf("advance to %s: %v", next, err)
		}
	}
	advance(work.PhaseImplementing, "", nil, "")
	advance(work.PhaseVerifying, "", nil, "")
	advance(work.PhaseMerging, "tests passed", nil, "")
	advance(work.PhaseDeploying, "", &VerifiedLandingV2{Commit: "a", Target: "main", TargetCommit: "b", Remote: "origin", RemoteCommit: "c"}, "")
	_, err = w.Advance(context.Background(), v.Item.ID, AdvanceWorkV2{ExpectedVersion: owned.Item.Version,
		SessionID: "session-a", Next: work.PhaseDone, NoDeploymentReason: "No deployment needed", Actor: "session-a"}, nil)
	var refusal *WorkError
	if !errors.As(err, &refusal) || refusal.Code != "steps_incomplete" {
		t.Fatalf("unfinished steps completion: %v", err)
	}
	for _, step := range steps {
		var completed WorkV2View
		completed, err = w.CompleteStep(context.Background(), v.Item.ID, step.ID, "session-a", owned.Item.Version, nil)
		if err != nil {
			t.Fatalf("complete %s: %v", step.Title, err)
		}
		owned.Item = completed.Item
	}
	advance(work.PhaseDone, "", nil, "No deployment needed")
}

func TestAssignmentDoesNotInventStepsForOneBulletOrDuplicateExistingSteps(t *testing.T) {
	w := newWorkV2Test(t)
	one, err := w.Create(context.Background(), NewWorkV2{ProjectID: "p", ProjectPath: "/p", Kind: work.KindIssue,
		Title: "One note", Description: "Context\n- This one bullet is explanatory", Actor: "local"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	one, err = w.Assign(context.Background(), one.Item.ID, AssignWorkV2{ExpectedVersion: one.Item.Version,
		Mode: "existing_session", SessionID: "session-a", TerminalID: "terminal-a", Actor: "local"}, false, nil)
	if err != nil || len(one.Steps) != 0 {
		t.Fatalf("single bullet assignment: %+v %v", one.Steps, err)
	}

	many, err := w.Create(context.Background(), NewWorkV2{ProjectID: "p", ProjectPath: "/p", Kind: work.KindIssue,
		Title: "Several notes", Description: "- First task\n- Second task", Actor: "local"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	many, err = w.Assign(context.Background(), many.Item.ID, AssignWorkV2{ExpectedVersion: many.Item.Version,
		Mode: "existing_session", SessionID: "session-a", TerminalID: "terminal-a", Actor: "local"}, false, nil)
	if err != nil || len(many.Steps) != 2 {
		t.Fatalf("first assignment: %+v %v", many.Steps, err)
	}
	reassigned, err := w.Assign(context.Background(), many.Item.ID, AssignWorkV2{ExpectedVersion: many.Item.Version,
		Mode: "existing_session", SessionID: "session-b", TerminalID: "terminal-b", Actor: "local"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	full, err := w.Item(context.Background(), many.Item.ID)
	if err != nil || len(full.Steps) != 2 || len(reassigned.Steps) != 0 {
		t.Fatalf("reassignment duplicated steps: returned=%+v stored=%+v err=%v", reassigned.Steps, full.Steps, err)
	}
}

func TestNewSessionSeedsDescriptionStepsOnlyWhenTheAssignmentActivates(t *testing.T) {
	w := newWorkV2Test(t)
	v, err := w.Create(context.Background(), NewWorkV2{ProjectID: "p", ProjectPath: "/p", Kind: work.KindFeature,
		Title: "Open a Root", Description: "1. Implement the change\n2. Verify the behavior",
		AcceptanceCriteria: "The change is implemented and its behavior is verified.", Actor: "local"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := w.Assign(context.Background(), v.Item.ID, AssignWorkV2{ExpectedVersion: v.Item.Version,
		Mode: "new_session", AssignmentID: "assignment-a", Actor: "local"}, true, nil)
	if err != nil || len(pending.Steps) != 0 || pending.Item.Phase != work.PhaseAssigning {
		t.Fatalf("pending assignment: %+v %v", pending, err)
	}
	active, err := w.FinishAssignment(context.Background(), v.Item.ID, FinishAssignmentV2{AssignmentID: "assignment-a",
		SessionID: "session-a", TerminalID: "terminal-a", RootAssignment: "root-a", Actor: "local"})
	if err != nil || len(active.Steps) != 2 || active.Steps[0].CreatedBy != "session-a" || active.Item.Phase != work.PhaseAssigned {
		t.Fatalf("active assignment: %+v %v", active, err)
	}
}

func TestARequestedUserActionIsBoundedAndOnlyBelongsToWaitingUser(t *testing.T) {
	w := newWorkV2Test(t)
	v := createWorkV2Test(t, w, work.KindIssue)
	assigned, err := w.Assign(context.Background(), v.Item.ID, AssignWorkV2{ExpectedVersion: v.Item.Version,
		Mode: "existing_session", SessionID: "session-a", TerminalID: "terminal-a", Actor: "local"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	action := "Choose an option"
	_, err = w.Edit(context.Background(), v.Item.ID, EditWorkV2{ExpectedVersion: assigned.Item.Version,
		UserAction: &action, Actor: "session-a", OwnerSession: "session-a"}, nil)
	var refusal *WorkError
	if !errors.As(err, &refusal) || refusal.Code != "user_action_requires_waiting_user" {
		t.Fatalf("action without waiting_user = %v", err)
	}
	waiting := work.ConditionWaitingUser
	tooLarge := strings.Repeat("x", workV2UserActionLimit+1)
	_, err = w.Edit(context.Background(), v.Item.ID, EditWorkV2{ExpectedVersion: assigned.Item.Version,
		Condition: &waiting, UserAction: &tooLarge, Actor: "session-a", OwnerSession: "session-a"}, nil)
	if !errors.As(err, &refusal) || refusal.Code != "user_action_too_large" {
		t.Fatalf("oversize action = %v", err)
	}
}

func TestPlanningNeverBecomesExecutableAndProposalNeedsOwnedEvidence(t *testing.T) {
	w := newWorkV2Test(t)
	planning := createWorkV2Test(t, w, work.KindPlan)
	if _, err := w.Assign(context.Background(), planning.Item.ID, AssignWorkV2{ExpectedVersion: 1,
		Mode: "existing_session", SessionID: "session-a", Actor: "local"}, false, nil); err == nil {
		t.Fatal("planning item was assignable")
	}
	executable := createWorkV2Test(t, w, work.KindIssue)
	assigned, err := w.Assign(context.Background(), executable.Item.ID, AssignWorkV2{ExpectedVersion: 1,
		Mode: "existing_session", SessionID: "session-a", Actor: "local"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := w.Propose(context.Background(), work.ProposalV2{ProjectID: "p", ProjectPath: "/p", Kind: work.KindIssue,
		Title: "Follow-up", Description: "A newly discovered concern", Reason: "Found while implementing",
		SuggestedAcceptance: "  The person can see the corrected result.\n", SessionID: "session-a", SourceWorkID: assigned.Item.ID})
	if err != nil || p.State != "pending" {
		t.Fatalf("proposal: %+v %v", p, err)
	}
	accepted, err := w.ResolveProposal(context.Background(), p.ID, "person", ProposalDecisionV2{Decision: "accept"}, nil)
	if err != nil || accepted.Item.AcceptanceCriteria != p.SuggestedAcceptance ||
		accepted.Item.AcceptanceVersion != 1 || accepted.Item.AcceptanceDigest != work.AcceptanceDigest(p.SuggestedAcceptance) ||
		strings.Contains(accepted.Item.Description, "Acceptance:") {
		t.Fatalf("accepted proposal = %+v %v", accepted.Item, err)
	}
	// Another Session may propose from what it saw on this Session's item.
	foreign, err := w.Propose(context.Background(), work.ProposalV2{ProjectID: "p", ProjectPath: "/p", Kind: work.KindIssue,
		Title: "Foreign", Description: "Seen on another Session's item", Reason: "Found while reviewing",
		SuggestedAcceptance: "The person can see the result.", SessionID: "session-b", SourceWorkID: assigned.Item.ID})
	if err != nil || foreign.SessionID != "session-b" || foreign.SourceWorkID != assigned.Item.ID {
		t.Fatalf("a proposal from another Session's item: %+v %v", foreign, err)
	}
	_, err = w.Propose(context.Background(), work.ProposalV2{ProjectID: "p", ProjectPath: "/p", Kind: work.KindIssue,
		Title: "Unfounded", Description: "Names nothing real", Reason: "No source",
		SuggestedAcceptance: "The person can see the result.", SessionID: "session-b", SourceWorkID: newWorkID()})
	var refusal *WorkError
	if !errors.As(err, &refusal) || refusal.Code != "proposal_source_invalid" {
		t.Fatalf("a proposal whose source does not exist: %v", err)
	}
	_, err = w.Propose(context.Background(), work.ProposalV2{ProjectID: "p", ProjectPath: "/p", Kind: work.KindIssue,
		Title: "Vague finish", Description: "Change the thing", Reason: "It matters",
		SessionID: "session-a", SourceWorkID: assigned.Item.ID})
	if !errors.As(err, &refusal) || refusal.Code != "invalid_proposal" {
		t.Fatalf("proposal without an observable result: %v", err)
	}
}

func TestPersonCommandsVersionReferenceImages(t *testing.T) {
	w := newWorkV2Test(t)
	v := createWorkV2Test(t, w, work.KindFeature)
	added, err := w.AddImage(context.Background(), v.Item.ID, AddImageV2{ExpectedVersion: v.Item.Version,
		Title: "state.png", Data: []byte("png"), MediaType: "image/png", Width: 3, Height: 2, Actor: "local"}, nil)
	if err != nil || added.Item.Version != v.Item.Version+1 || len(added.Images) != 1 {
		t.Fatalf("add: %+v %v", added, err)
	}
	// Only what Normalize writes is stored.
	if _, err := w.AddImage(context.Background(), v.Item.ID, AddImageV2{ExpectedVersion: added.Item.Version,
		Title: "state.gif", Data: []byte("gif"), MediaType: "image/gif", Width: 3, Height: 2, Actor: "local"}, nil); err == nil {
		t.Fatal("a reference image in a media type Normalize never writes was stored")
	}
	full, err := w.Item(context.Background(), v.Item.ID)
	if err != nil || len(full.Images) != 1 || full.Images[0].Title != "state.png" {
		t.Fatalf("read: %+v %v", full, err)
	}
	if _, err := w.DeleteImage(context.Background(), v.Item.ID, full.Images[0].ID, v.Item.Version, "local", nil); err == nil {
		t.Fatal("a stale version deleted a reference image")
	}
	deleted, err := w.DeleteImage(context.Background(), v.Item.ID, full.Images[0].ID, added.Item.Version, "local", nil)
	if err != nil || deleted.Item.Version != added.Item.Version+1 {
		t.Fatalf("delete: %+v %v", deleted, err)
	}
	full, _ = w.Item(context.Background(), v.Item.ID)
	if len(full.Images) != 0 {
		t.Fatalf("deleted image remains: %+v", full.Images)
	}
}

func TestCompletionReportIsAnOwnedDocumentAndSurvivesCompletionProjections(t *testing.T) {
	w := newWorkV2Test(t)
	v := createWorkV2Test(t, w, work.KindIssue)
	owned, err := w.Assign(context.Background(), v.Item.ID, AssignWorkV2{ExpectedVersion: v.Item.Version,
		Mode: "existing_session", SessionID: "session-a", TerminalID: "terminal-a", Actor: "local"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The report may come from a Session that does not own the item.
	reported, err := w.AddDocument(context.Background(), v.Item.ID, AddDocumentV2{ExpectedVersion: owned.Item.Version,
		SessionID: "session-b", Role: "completion_report", Title: "Completion report",
		Body: "The root cause was an unstable freshness field."}, nil)
	if err != nil || len(reported.Documents) != 1 || reported.Documents[0].Role != "completion_report" {
		t.Fatalf("report: %+v %v", reported, err)
	}
	owned.Item = reported.Item
	advance := func(next work.Phase, verification string, landing *VerifiedLandingV2, deployment string) {
		t.Helper()
		owned, err = w.Advance(context.Background(), v.Item.ID, AdvanceWorkV2{ExpectedVersion: owned.Item.Version,
			SessionID: "session-a", Next: next, Verification: verification, Landing: landing,
			Deployment: deployment, Actor: "session-a"}, nil)
		if err != nil {
			t.Fatalf("advance to %s: %v", next, err)
		}
	}
	advance(work.PhaseImplementing, "", nil, "")
	advance(work.PhaseVerifying, "", nil, "")
	advance(work.PhaseMerging, "tests passed", nil, "")
	advance(work.PhaseDeploying, "", &VerifiedLandingV2{Commit: "a", Target: "main", TargetCommit: "b", Remote: "origin", RemoteCommit: "c"}, "")
	advance(work.PhaseDone, "", nil, "production deployment receipt")
	// Done is closed: a report sent afterwards answers item_terminal.
	_, err = w.AddDocument(context.Background(), v.Item.ID, AddDocumentV2{ExpectedVersion: AnyVersion,
		SessionID: "session-a", Role: "spec", Title: "Late", Body: "too late"}, nil)
	if workErrorCode(t, err) != "item_terminal" {
		t.Fatalf("a document on a done item: %v", err)
	}

	listed, _, err := w.List(context.Background(), "", "", "all", "")
	if err != nil || len(listed) != 1 || len(listed[0].Documents) != 1 {
		t.Fatalf("Board projection: %+v %v", listed, err)
	}
	recent, _, err := w.RecentlyCompleted(context.Background(), "session-a")
	if err != nil || len(recent) != 1 || len(recent[0].Documents) != 1 ||
		recent[0].Documents[0].Body != "The root cause was an unstable freshness field." {
		t.Fatalf("Session projection: %+v %v", recent, err)
	}
}

func TestPersonAddsImagesOnlyBeforeDirectTodoDelivery(t *testing.T) {
	w := newWorkV2Test(t)
	todo, err := w.CreateDirectTodo(context.Background(), NewDirectTodoV2{
		SessionID: "session-a", Text: "Use this screenshot", Actor: "local",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	added, image, err := w.AddDirectTodoImage(context.Background(), todo.ID, AddDirectTodoImageV2{
		ExpectedVersion: todo.Version, SessionID: todo.SessionID, Title: "screen.png",
		Data: []byte("jpeg"), MediaType: "image/jpeg", Width: 3, Height: 2, Actor: "local",
	}, nil)
	if err != nil || added.Version != todo.Version+1 || image.TodoID != todo.ID || image.MediaType != "image/jpeg" {
		t.Fatalf("add: %+v %+v %v", added, image, err)
	}
	images, err := w.DirectTodoImages(context.Background(), todo.ID)
	if err != nil || len(images) != 1 || images[0].Title != "screen.png" {
		t.Fatalf("read: %+v %v", images, err)
	}
	if _, err := w.MarkDirectTodoSent(context.Background(), todo.ID, todo.SessionID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.AddDirectTodoImage(context.Background(), todo.ID, AddDirectTodoImageV2{
		ExpectedVersion: added.Version + 1, SessionID: todo.SessionID, Data: []byte("png"), Width: 1, Height: 1,
	}, nil); err == nil {
		t.Fatal("a delivered to-do accepted another image")
	}
}

func TestAnUnreadDeliveryCanBeSentAgainOnceItHasWaited(t *testing.T) {
	w := newWorkV2Test(t)
	todo, err := w.CreateDirectTodo(context.Background(), NewDirectTodoV2{
		SessionID: "session-a", Text: "Please handle this", Actor: "local",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := time.Unix(1_790_000_001, 0)
	if _, err := w.MarkDirectTodoSent(context.Background(), todo.ID, todo.SessionID, first); err != nil {
		t.Fatal(err)
	}
	early := first.Add(DirectTodoResendAfter - time.Second)
	if _, err := w.MarkDirectTodoSent(context.Background(), todo.ID, todo.SessionID, early); err == nil {
		t.Fatal("an unread delivery was sent again inside the double-send window")
	} else if e, ok := err.(*WorkError); !ok || e.Code != "todo_awaiting_read" {
		t.Fatalf("early resend: %T %v", err, err)
	}
	// The Session never read its queue. Past the window the person is no
	// longer locked out of the only way to reach it.
	late := first.Add(DirectTodoResendAfter)
	resent, err := w.MarkDirectTodoSent(context.Background(), todo.ID, todo.SessionID, late)
	if err != nil || !resent.SentAt.Equal(late) || !resent.ReadAt.IsZero() {
		t.Fatalf("late resend: %+v %v", resent, err)
	}
}

func TestDirectTodoCanBeSentAgainOnlyAfterTheSessionReadsIt(t *testing.T) {
	w := newWorkV2Test(t)
	todo, err := w.CreateDirectTodo(context.Background(), NewDirectTodoV2{
		SessionID: "session-a", Text: "Please handle this", Actor: "local",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := time.Unix(1_790_000_001, 0)
	sent, err := w.MarkDirectTodoSent(context.Background(), todo.ID, todo.SessionID, first)
	if err != nil || !sent.SentAt.Equal(first) || !sent.ReadAt.IsZero() {
		t.Fatalf("first send: %+v %v", sent, err)
	}
	if _, err := w.MarkDirectTodoSent(context.Background(), todo.ID, todo.SessionID, first.Add(time.Second)); err == nil {
		t.Fatal("an unread delivery was sent again")
	} else if e, ok := err.(*WorkError); !ok || e.Code != "todo_awaiting_read" {
		t.Fatalf("unread resend: %T %v", err, err)
	}
	rows, _, err := w.DirectTodos(context.Background(), todo.SessionID, false, true)
	if err != nil || len(rows) != 1 || rows[0].ReadAt.IsZero() {
		t.Fatalf("read: %+v %v", rows, err)
	}
	second := first.Add(2 * time.Second)
	resent, err := w.MarkDirectTodoSent(context.Background(), todo.ID, todo.SessionID, second)
	if err != nil || !resent.SentAt.Equal(second) || !resent.ReadAt.IsZero() {
		t.Fatalf("resend: %+v %v", resent, err)
	}
}
