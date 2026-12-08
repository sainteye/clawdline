package app

import (
	"context"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/workv2"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type AssignWorkV2 struct {
	ExpectedVersion int64
	// ConvertKind converts an unassigned Plan as part of a Session claim.
	ConvertKind  work.Kind
	Mode         string
	SessionID    string
	TerminalID   string
	Assistant    string
	Model        string
	Actor        string
	AssignmentID string
	// Claim is the person's message a Session claims the item on
	// (ClaimFromSession), or, with Claim.Assigned, assigns it to a new
	// Session on (RunAssignment); nil for a person's own assignment.
	Claim *work.CreatedViaV2
	// EpicOwner is the Session assigning a child of the Epic it owns
	// (epic_children.go); empty for a person's own assignment. The owner
	// check is made inside the assignment's transaction.
	EpicOwner string
	// Persona is the built-in persona a new Session is opened as; empty for
	// none. The transport checks it against the catalog before this is built.
	Persona string
	// GatePreview is the mode already composed into a new Root Assignment.
	// Direct callers leave it nil and this application reads settings itself.
	GatePreview *WorkV2GateSettings
	// CycleBaseCommit is read before the transaction from the item's Project
	// repository. It is stored only if this assignment captures verify=true.
	CycleBaseCommit string
}

func descriptionStepTitles(description string) []string {
	return workv2.DescriptionStepTitles(description)
}

// seedDescriptionSteps turns the description's list into steps for an item
// that has none. An item that was a Plan seeds nothing: its description is
// analysis, not a checklist, so its owner adds steps explicitly. Every
// conversion has a Plan on one side (ConvertKind, and a claim's ConvertKind in
// Assign), so any item.converted event in the history means it was one.
func seedDescriptionSteps(tx *store.WorkV2Tx, item work.ItemV2, session string, at time.Time) ([]work.StepV2, error) {
	existing, err := tx.Items().Steps(item.ID)
	if err != nil || len(existing) > 0 {
		return nil, err
	}
	if converted, _, err := tx.Items().LatestEventOf(item.ID, "item.converted"); err != nil || converted != "" {
		return nil, err
	}
	titles := descriptionStepTitles(item.Description)
	steps := make([]work.StepV2, 0, len(titles))
	for position, title := range titles {
		step := work.StepV2{ID: newWorkID(), WorkID: item.ID, Title: title, Position: int64(position),
			CreatedBy: session, CreatedAt: at, Version: 1}
		if err := tx.Items().AddStep(step); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, nil
}

func validateAssignPreconditions(tx *store.WorkV2Tx, id string, prev work.ItemV2, c AssignWorkV2) error {
	if !VersionHolds(c.ExpectedVersion, prev.Version) {
		return ledger.ErrConflict
	}
	if c.ConvertKind != "" {
		if c.Claim == nil || c.Claim.Assigned || prev.Kind != work.KindPlan ||
			prev.Phase != work.PhaseCreated || prev.ParentID != "" {
			return work.RefuseV2("item_not_convertible", "Only a top-level item that has not entered implementation can be converted.")
		}
		if !c.ConvertKind.Executable() {
			return work.RefuseV2("conversion_kind_not_executable", "Convert a Plan to an epic, feature, refactor, or issue.")
		}
	} else if prev.Planning() {
		return work.RefuseV2("planning_not_assignable", "A Plan stays in Planning; convert it to executable work first.")
	}
	if prev.Phase.Terminal() {
		return work.RefuseV2("item_terminal", "Reopen terminal work before assigning it.")
	}
	if c.Claim != nil {
		if c.Claim.Assigned {
			if err := runMayAssign(prev, c); err != nil {
				return err
			}
		}
		if err := claimable(tx, prev, c.Actor); err != nil {
			return err
		}
	}
	if c.EpicOwner != "" {
		if err := epicOwnerMayAssign(tx, prev, c.EpicOwner); err != nil {
			return err
		}
	}
	// A new Session still standing on its first screen will be briefed as
	// this item's owner the moment the person answers it; a second
	// assignment meanwhile would give the item two.
	if awaited, err := tx.Assignments().AwaitedAssignment(id); err != nil {
		return err
	} else if awaited.ID != "" {
		return work.RefuseV2("assignment_awaiting_dialog", "A new Session opened for this item is waiting "+
			"for you to answer its first screen. Answer it, or close its tab, before assigning again.")
	}
	return nil
}

func buildAssignmentRecord(id string, prev work.ItemV2, c AssignWorkV2, pending bool, gates WorkV2GateSettings, now time.Time) (work.AssignmentV2, error) {
	assignmentID := c.AssignmentID
	if assignmentID == "" {
		assignmentID = newWorkID()
	}
	state := "active"
	if pending {
		state = "assigning"
	}
	a := work.AssignmentV2{ID: assignmentID, WorkID: id, Mode: c.Mode, SessionID: c.SessionID,
		TerminalID: c.TerminalID, Assistant: c.Assistant, Model: c.Model, State: state,
		HumanActor: c.Actor, CreatedAt: now, UpdatedAt: now, ClaimedVia: c.Claim, Persona: c.Persona}
	if pending && !prev.HasGateSnapshot() {
		preview := prev
		if err := captureWorkV2Gates(&preview, gates, now); err != nil {
			return work.AssignmentV2{}, err
		}
		a.GatePreviewed, a.PlanningGate, a.VerifyGate = true, preview.PlanningGate, preview.VerifyGate
		if preview.VerifyGate {
			a.CycleBaseCommit = c.CycleBaseCommit
		}
	}
	if !pending && strings.TrimSpace(a.SessionID) == "" {
		return work.AssignmentV2{}, work.RefuseV2("session_required", "An active assignment needs a Session conversation id.")
	}
	if pending && c.Mode != "new_session" {
		return work.AssignmentV2{}, work.RefuseV2("invalid_assignment", "Only a new Session has an assigning state.")
	}
	if c.Persona != "" && c.Mode != "new_session" {
		return work.AssignmentV2{}, work.RefuseV2("persona_not_applicable", "A persona is chosen when a new Session opens.")
	}
	return a, nil
}

func applyAssignedItemState(prev work.ItemV2, old, a work.AssignmentV2, c AssignWorkV2, pending bool, gates WorkV2GateSettings, now time.Time) (work.ItemV2, error) {
	next := prev
	if pending {
		if old.ID == "" && prev.Phase == work.PhaseCreated {
			next.Phase = work.PhaseAssigning
		}
	} else {
		next.OwnerSession = a.SessionID
		next.Condition = ""
		next.UserAction, next.DecisionID = "", ""
		if prev.Phase == work.PhaseCreated || prev.Phase == work.PhaseAssigning {
			next.Phase = work.PhaseAssigned
		}
		if err := captureWorkV2Gates(&next, gates, now); err != nil {
			return work.ItemV2{}, err
		}
		if next.VerifyGate && next.CycleBaseCommit == "" {
			next.CycleBaseCommit = c.CycleBaseCommit
		}
	}
	next.UpdatedAt = now
	return next, nil
}

func (w *WorkSystemV2) Assign(ctx context.Context, id string, c AssignWorkV2, pending bool, file WorkV2Filer) (WorkV2View, error) {
	var gates WorkV2GateSettings
	probe, err := w.Store.WorkV2Item(ctx, id)
	if err != nil {
		return WorkV2View{}, mapWorkV2Error(err)
	}
	if !probe.HasGateSnapshot() {
		if pending && c.GatePreview != nil {
			gates = *c.GatePreview
		} else {
			gates, err = w.currentGateSettings(ctx)
			if err != nil {
				return WorkV2View{}, err
			}
		}
	}
	var out WorkV2View
	err = w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if err := validateAssignPreconditions(tx, id, prev, c); err != nil {
			return err
		}
		if c.ConvertKind != "" {
			converted := prev
			converted.Kind = c.ConvertKind
			converted.UpdatedAt = w.now()
			if err := tx.Items().PutItem(prev, converted, "item.converted", c.Actor, payload(map[string]string{
				"from": string(prev.Kind), "to": string(converted.Kind),
			})); err != nil {
				return err
			}
			prev = converted
			prev.Version++
		}
		now := w.now()
		a, err := buildAssignmentRecord(id, prev, c, pending, gates, now)
		if err != nil {
			return err
		}
		old, err := tx.Assignments().ActiveAssignment(id)
		if err != nil {
			return err
		}
		if !pending && old.ID != "" {
			old.State, old.ReleasedAt, old.UpdatedAt = "released", now, now
			if err := tx.Assignments().UpdateAssignment(old); err != nil {
				return err
			}
		}
		if err := tx.Assignments().CreateAssignment(a); err != nil {
			return err
		}
		seeded := []work.StepV2{}
		if !pending {
			seeded, err = seedDescriptionSteps(tx, prev, a.SessionID, now)
			if err != nil {
				return err
			}
		}
		next, err := applyAssignedItemState(prev, old, a, c, pending, gates, now)
		if err != nil {
			return err
		}
		fields := map[string]any{"assignment_id": a.ID, "mode": a.Mode, "pending": pending,
			"session_id": a.SessionID, "seeded_steps": len(seeded)}
		if old.ID != "" {
			fields["previous_session"] = old.SessionID
		}
		if c.Claim != nil {
			fields["via_run"], fields["claimed"], fields["excerpt"] = c.Claim.Run, !c.Claim.Assigned, c.Claim.Excerpt
			if c.Claim.Assigned {
				fields["assigned_by"], fields["persona"] = c.Claim.Session, c.Claim.Persona
			}
		}
		if err := tx.Items().PutItem(prev, next, "item.assigned", c.Actor, payload(fields)); err != nil {
			return err
		}
		next.Version++
		out = WorkV2View{Item: next, Assignments: []work.AssignmentV2{a}, Steps: seeded}
		if file != nil {
			if k, ans, ok := file(out); ok {
				return tx.CompleteReceipt(k, ans)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

type FinishAssignmentV2 struct {
	AssignmentID    string
	SessionID       string
	TerminalID      string
	RootAssignment  string
	Failure         string
	Actor           string
	CycleBaseCommit string
}

func (w *WorkSystemV2) FinishAssignment(ctx context.Context, workID string, c FinishAssignmentV2) (WorkV2View, error) {
	var gates WorkV2GateSettings
	if c.Failure == "" {
		probe, err := w.Store.WorkV2Item(ctx, workID)
		if err != nil {
			return WorkV2View{}, mapWorkV2Error(err)
		}
		if !probe.HasGateSnapshot() {
			pending, assignmentErr := w.Store.WorkV2Assignment(ctx, c.AssignmentID)
			if assignmentErr == nil && pending.GatePreviewed {
				gates = WorkV2GateSettings{Planning: pending.PlanningGate, Verify: pending.VerifyGate}
			} else {
				gates, err = w.currentGateSettings(ctx)
				if err != nil {
					return WorkV2View{}, err
				}
			}
		}
	}
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(workID)
		if err != nil {
			return err
		}
		pending, err := tx.Assignments().Assignment(c.AssignmentID)
		if err != nil || pending.WorkID != workID || pending.State != "assigning" {
			return work.RefuseV2("assignment_not_pending", "No pending assignment has that id.")
		}
		now := w.now()
		next := prev
		pending.UpdatedAt, pending.RootAssignment = now, c.RootAssignment
		if c.Failure != "" {
			pending.State, pending.Failure = "failed", c.Failure
			if prev.UserAction == AssignmentDialogAction {
				next.Condition, next.UserAction, next.DecisionID = "", "", ""
			}
			if prev.OwnerSession == "" {
				next.Phase, next.Condition = work.PhaseCreated, work.ConditionAssignmentFailed
				next.UserAction = ""
			}
		} else {
			if strings.TrimSpace(c.SessionID) == "" {
				return work.RefuseV2("session_required", "A successful assignment resolved no conversation id.")
			}
			old, err := tx.Assignments().ActiveAssignment(workID)
			if err != nil {
				return err
			}
			if old.ID != "" {
				old.State, old.ReleasedAt, old.UpdatedAt = "released", now, now
				if err := tx.Assignments().UpdateAssignment(old); err != nil {
					return err
				}
			}
			pending.State, pending.SessionID, pending.TerminalID = "active", c.SessionID, c.TerminalID
			next.OwnerSession, next.Condition, next.UserAction, next.DecisionID = c.SessionID, "", "", ""
			if prev.Phase == work.PhaseCreated || prev.Phase == work.PhaseAssigning {
				next.Phase = work.PhaseAssigned
			}
			if err := captureWorkV2Gates(&next, gates, now); err != nil {
				return err
			}
			if next.VerifyGate && next.CycleBaseCommit == "" {
				next.CycleBaseCommit = pending.CycleBaseCommit
				if next.CycleBaseCommit == "" {
					next.CycleBaseCommit = c.CycleBaseCommit
				}
			}
		}
		seeded := []work.StepV2{}
		if c.Failure == "" {
			seeded, err = seedDescriptionSteps(tx, prev, c.SessionID, now)
			if err != nil {
				return err
			}
		}
		if err := tx.Assignments().UpdateAssignment(pending); err != nil {
			return err
		}
		next.UpdatedAt = now
		kind := "assignment.activated"
		if c.Failure != "" {
			kind = "assignment.failed"
		}
		if err := tx.Items().PutItem(prev, next, kind, c.Actor, payload(map[string]any{
			"assignment_id": pending.ID, "root_assignment_id": c.RootAssignment, "failure": c.Failure,
			"seeded_steps": len(seeded)})); err != nil {
			return err
		}
		next.Version++
		out = WorkV2View{Item: next, Assignments: []work.AssignmentV2{pending}, Steps: seeded}
		return nil
	})
	return out, mapWorkV2Error(err)
}

// AssignmentDialogAction is what a Board item waiting on its new Session's
// first screen asks of the person. It is the daemon's own sentence, so a
// failed assignment can take back exactly this and nothing a Session wrote.
const AssignmentDialogAction = "新開的 Session 一開啟就停在一個需要你回答的畫面（例如 Codex 的更新提示）。" +
	"請到那個 Session 回答；回答後工作說明會自動送出。不想繼續的話，關掉那個分頁即可。"

// AwaitDialogV2 is a pending new-Session assignment whose Feature Root was
// opened and stopped on a dialog (orchestrator root_dialog.go).
type AwaitDialogV2 struct {
	AssignmentID   string
	RootAssignment string
	TerminalID     string
	Actor          string
}

// AwaitAssignmentDialog keeps a new-Session assignment pending while its
// Session waits for the person to answer its first screen: the Root
// Assignment and the tab are recorded on it, so the assignment can be
// finished when that Root is briefed or fails (WorkV2AwaitedAssignments), and
// the item asks the person to answer.
func (w *WorkSystemV2) AwaitAssignmentDialog(ctx context.Context, workID string, c AwaitDialogV2) (WorkV2View, error) {
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(workID)
		if err != nil {
			return err
		}
		pending, err := tx.Assignments().Assignment(c.AssignmentID)
		if err != nil || pending.WorkID != workID || pending.State != "assigning" {
			return work.RefuseV2("assignment_not_pending", "No pending assignment has that id.")
		}
		now := w.now()
		pending.RootAssignment, pending.TerminalID, pending.UpdatedAt = c.RootAssignment, c.TerminalID, now
		if err := tx.Assignments().UpdateAssignment(pending); err != nil {
			return err
		}
		next := prev
		next.Condition, next.UserAction, next.UpdatedAt, next.DecisionID = work.ConditionWaitingUser, AssignmentDialogAction, now, ""
		if err := tx.Items().PutItem(prev, next, "assignment.awaiting_dialog", c.Actor, payload(map[string]any{
			"assignment_id": pending.ID, "root_assignment_id": c.RootAssignment})); err != nil {
			return err
		}
		next.Version++
		out = WorkV2View{Item: next, Assignments: []work.AssignmentV2{pending}}
		return nil
	})
	return out, mapWorkV2Error(err)
}

// AwaitedAssignments is every pending assignment waiting on a Feature Root.
func (w *WorkSystemV2) AwaitedAssignments(ctx context.Context) ([]work.AssignmentV2, error) {
	return w.Store.WorkV2AwaitedAssignments(ctx)
}

func (w *WorkSystemV2) Unassign(ctx context.Context, id string, expected int64, actor string, file WorkV2Filer) (WorkV2View, error) {
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if prev.Version != expected {
			return ledger.ErrConflict
		}
		a, err := tx.Assignments().ActiveAssignment(id)
		if err != nil {
			return err
		}
		if a.ID == "" {
			return work.RefuseV2("item_unassigned", "This item has no active owner.")
		}
		now := w.now()
		a.State, a.ReleasedAt, a.UpdatedAt = "released", now, now
		if err := tx.Assignments().UpdateAssignment(a); err != nil {
			return err
		}
		next := prev
		next.Phase, next.OwnerSession, next.Condition, next.UserAction, next.UpdatedAt, next.DecisionID = work.PhaseCreated, "", "", "", now, ""
		if err := tx.Items().PutItem(prev, next, "item.unassigned", actor, payload(map[string]any{"assignment_id": a.ID})); err != nil {
			return err
		}
		next.Version++
		out = WorkV2View{Item: next}
		if file != nil {
			if k, ans, ok := file(out); ok {
				return tx.CompleteReceipt(k, ans)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

// ReleaseAtClose takes a closing Session off an item it had already asked the
// person to deploy. The item keeps waiting_user and its link to the same open
// decision (work.ReleaseAtClose); the person's answer then leaves it unassigned
// for the Epic owner or the person to reassign. An item with no active owner
// any more answers item_unassigned, so a repeated close is harmless; one that
// no longer awaits the person to deploy is refused, and the close with it.
func (w *WorkSystemV2) ReleaseAtClose(ctx context.Context, id string, expected int64, actor string) (WorkV2View, error) {
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if prev.Version != expected {
			return ledger.ErrConflict
		}
		a, err := tx.Assignments().ActiveAssignment(id)
		if err != nil {
			return err
		}
		if a.ID == "" {
			return work.RefuseV2("item_unassigned", "This item has no active owner.")
		}
		if !prev.AwaitsPersonToDeploy() {
			return work.RefuseV2("item_not_awaiting_deploy", "This item no longer waits on the person to deploy it.")
		}
		d, err := tx.Items().Decision(prev.DecisionID)
		if err != nil {
			return err
		}
		if d.State != work.DecisionOpen {
			return work.RefuseV2("item_not_awaiting_deploy", "The decision this item waits on is no longer open.")
		}
		now := w.now()
		a.State, a.ReleasedAt, a.UpdatedAt = "released", now, now
		if err := tx.Assignments().UpdateAssignment(a); err != nil {
			return err
		}
		next := work.ReleaseAtClose(prev, now)
		if err := tx.Items().PutItem(prev, next, "item.released_at_close", actor, payload(map[string]any{
			"assignment_id": a.ID, "session_id": prev.OwnerSession, "decision_id": prev.DecisionID,
			"note": "The Session that built this has closed; the deploy question stays open."})); err != nil {
			return err
		}
		next.Version++
		out = WorkV2View{Item: next}
		return nil
	})
	return out, mapWorkV2Error(err)
}
