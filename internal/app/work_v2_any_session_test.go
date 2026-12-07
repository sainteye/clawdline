package app

import (
	"context"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// Any Session on this machine may act on an open item another Session owns:
// the owner stays the assignment, and the item's history names the Session
// that acted (2026-11-29).
func TestAnotherSessionActsOnAnOpenItemAndHistoryNamesIt(t *testing.T) {
	ctx := context.Background()
	w := newWorkV2Test(t)
	v := implementingWorkV2Test(t, w)
	id := v.Item.ID

	title := "Refined by a reviewer"
	v, err := w.Edit(ctx, id, EditWorkV2{ExpectedVersion: AnyVersion, Title: &title,
		Actor: "session-b", OwnerSession: "session-b"}, nil)
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	stepped, err := w.AddStep(ctx, id, AddStepV2{ExpectedVersion: AnyVersion, SessionID: "session-b", Title: "Check the log"}, nil)
	if err != nil {
		t.Fatalf("add step: %v", err)
	}
	if _, err := w.CompleteStep(ctx, id, stepped.Steps[0].ID, "session-b", AnyVersion, nil); err != nil {
		t.Fatalf("complete step: %v", err)
	}
	if _, err := w.AddDocument(ctx, id, AddDocumentV2{ExpectedVersion: AnyVersion, SessionID: "session-b",
		Role: work.DocumentCompletionReport, Title: "Completion report", Body: "Found and fixed."}, nil); err != nil {
		t.Fatalf("add document: %v", err)
	}
	landedTaskFor(t, w, "7a5c0000-0000-4000-8000-0000000000b2", id)
	done, err := w.Finish(ctx, id, FinishWorkV2{ExpectedVersion: AnyVersion, SessionID: "session-b", Actor: "session-b",
		Verification: "focused tests passed", Deployment: "synthetic deployment verified"}, nil)
	if err != nil || done.Item.Phase != work.PhaseDone {
		t.Fatalf("finish by another Session: %+v %v", done.Item, err)
	}

	events, err := w.Store.WorkV2Events(ctx, id, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	byKind := map[string]string{}
	for _, e := range events {
		byKind[e.Kind] = e.Actor
	}
	for _, kind := range []string{"step.added", "step.completed", "document.added"} {
		if byKind[kind] != "session-b" {
			t.Fatalf("%s names %q, not the Session that acted; events %+v", kind, byKind[kind], events)
		}
	}
	sawPhase := false
	for _, e := range events {
		if e.Kind == "item.phase_changed" && e.Actor == "session-b" {
			sawPhase = true
		}
	}
	if !sawPhase {
		t.Fatalf("no phase change names the Session that finished it: %+v", events)
	}

	// Closed is closed: changing it starts with a person reopening it.
	if _, err := w.AddStep(ctx, id, AddStepV2{ExpectedVersion: AnyVersion, SessionID: "session-a", Title: "Late"}, nil); workErrorCode(t, err) != "item_terminal" {
		t.Fatalf("a step on a done item: %v", err)
	}
}

func TestAnAgentCompletesAnotherSessionsTodo(t *testing.T) {
	ctx := context.Background()
	w := newWorkV2Test(t)
	td, err := w.CreateDirectTodo(ctx, NewDirectTodoV2{SessionID: "session-a", Text: "Rotate the log", Actor: "local"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	done, err := w.CompleteDirectTodo(ctx, td.ID, "session-b", "session-b", false, nil)
	if err != nil || done.CompletedAt.IsZero() || done.CompletedBy != "session-b" || done.SessionID != "session-a" {
		t.Fatalf("another Session completing a to-do: %+v %v", done, err)
	}
}

// A Session that does not own a verify-on item may register its candidate:
// the round's maker is that Session, so the checker's results go back to it,
// and a candidate naming a different maker than the sender is still refused.
func TestAnotherSessionEntersVerificationAsTheCandidatesMaker(t *testing.T) {
	ctx := context.Background()
	w := newWorkV2Test(t)
	w.GateSettings = func(context.Context) (WorkV2GateSettings, error) { return WorkV2GateSettings{Verify: true}, nil }
	created := createWorkV2Test(t, w, work.KindIssue)
	owner, other := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	assigned, err := w.Assign(ctx, created.Item.ID, AssignWorkV2{ExpectedVersion: created.Item.Version,
		Mode: "existing_session", SessionID: owner, Actor: "person", CycleBaseCommit: strings.Repeat("0", 40)}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	implementing, err := w.Advance(ctx, created.Item.ID, AdvanceWorkV2{ExpectedVersion: assigned.Item.Version,
		SessionID: owner, Next: work.PhaseImplementing, Actor: owner}, nil)
	if err != nil {
		t.Fatal(err)
	}
	full, err := w.Item(ctx, created.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	var active work.AssignmentV2
	for _, a := range full.Assignments {
		if a.State == "active" {
			active = a
		}
	}
	enter := func(sender, maker, seed string) (WorkV2View, error) {
		roundID := gateDeterministicID(created.Item.ID + ":round:" + seed)
		candidate := contract.WorkGateCandidateReceipt{Repository: implementing.Item.ProjectPath, Worktree: implementing.Item.ProjectPath,
			Branch: "feature", Commit: strings.Repeat("a", 40), Tree: strings.Repeat("b", 40),
			AssignmentID: active.ID, OwnerSessionID: maker, Cycle: implementing.Item.Cycle,
			CriteriaVersion: implementing.Item.AcceptanceVersion, CriteriaDigest: implementing.Item.AcceptanceDigest,
			CreatedAt: w.now().Unix()}
		return w.Advance(ctx, created.Item.ID, AdvanceWorkV2{ExpectedVersion: AnyVersion, SessionID: sender,
			Next: work.PhaseVerifying, Actor: sender, Candidate: &candidate, RoundID: roundID,
			AttemptID: gateDeterministicID(roundID + ":attempt:0")}, nil)
	}
	if _, err := enter(other, owner, "mismatch"); workErrorCode(t, err) != "verification_candidate_required" {
		t.Fatalf("a candidate whose maker is not its sender: %v", err)
	}
	verifying, err := enter(other, other, "other")
	if err != nil || verifying.Item.Phase != work.PhaseVerifying || verifying.Item.OwnerSession != owner {
		t.Fatalf("another Session entering verification: %+v %v", verifying.Item, err)
	}
	round, err := workV2Store(t, w).Work.Gates.WorkGateRound(ctx, gateDeterministicID(created.Item.ID+":round:other"))
	if err != nil || round.Candidate.OwnerSessionID != other {
		t.Fatalf("the round's maker: %+v %v", round.Candidate, err)
	}
}
