package app

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/workv2"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// linkableDecision refuses a decision an item's waiting_user may not point
// at: one that does not exist, that another Session asked, that is about
// another item, or that is no longer open. Each is its own code, so the
// Agent can tell "ask again" from "ask about this item".
func linkableDecision(tx *store.WorkV2Tx, item work.ItemV2, id string) error {
	d, err := tx.Items().Decision(id)
	if errors.Is(err, ledger.ErrNoDecision) {
		return workV2Error(http.StatusNotFound, "decision_not_found",
			"No decision has that decision_id; open one with POST /v1/orchestrator/decisions first.")
	}
	if err != nil {
		return err
	}
	switch {
	case d.Session != item.OwnerSession:
		return workV2Error(http.StatusConflict, "decision_other_session", "That decision was asked by another Session.")
	case d.WorkID != item.ID:
		return workV2Error(http.StatusConflict, "decision_other_item",
			"That decision is about another Board item; open one with this item's work_id.")
	case d.State != work.DecisionOpen:
		return workV2ErrorRaw(http.StatusConflict, "decision_not_open",
			"That decision is "+string(d.State)+"; a closed question cannot be waited on. Open a new one.")
	}
	return nil
}

type EditWorkV2 struct {
	ExpectedVersion    int64
	Title              *string
	Description        *string
	AcceptanceCriteria *string
	Condition          *work.Condition
	UserAction         *string
	// DecisionID points waiting_user at an open decision the owning Session
	// asked about this item (POST /v1/orchestrator/decisions). An Agent's
	// waiting_user needs one; its answer, or its default, ends the wait.
	DecisionID *string
	// ReviewRequired sets the person's "Needs independent review" switch on a
	// Feature. Like the deployment policy, the person may change it and the
	// Agent may not.
	ReviewRequired *bool
	Actor          string
	OwnerSession   string
	Person         bool
	// RevisionRun is a daemon-issued message from the person to the Session
	// relaying it (OwnerSession here). Only the dedicated acceptance revision
	// route sets it.
	RevisionRun *work.Run
	// Base is what the person's editor started from. With it, the item
	// version no longer decides: an agent's step, document, phase or gate
	// write never refuses the person's title or description edit, and only a
	// field the edit changed that also changed elsewhere, to a different
	// value, is a field_conflict. Without it the version check is unchanged.
	Base *EditWorkV2Base
	// OverwriteConflicts keeps the edit's value for every conflicting field.
	OverwriteConflicts bool
}

// EditWorkV2Base holds the editable values a person's edit was made against.
// A nil field is unknown: if the edit patches it and the item moved on, that
// field conflicts rather than being guessed.
type EditWorkV2Base struct {
	Title              *string
	Description        *string
	AcceptanceCriteria *string
	ReviewRequired     *bool
}

// The fields a Board field_conflict can name, in the order they are reported.
const (
	WorkV2FieldTitle          = workv2.FieldTitle
	WorkV2FieldDescription    = workv2.FieldDescription
	WorkV2FieldAcceptance     = workv2.FieldAcceptance
	WorkV2FieldReviewRequired = workv2.FieldReviewRequired
)

// rebaseWorkV2Edit decides a based edit against the item as it is now. A
// patched field the edit left at its base value is dropped, so a change saved
// elsewhere is never written back; a changed one is kept unless the item
// changed it too, to a different value. Condition, user action and decision
// are not part of the base and still need the exact version.
func rebaseWorkV2Edit(prev work.ItemV2, c EditWorkV2) (EditWorkV2, error) {
	if prev.Version == c.ExpectedVersion {
		return c, nil
	}
	if c.Condition != nil || c.UserAction != nil || c.DecisionID != nil || c.AcceptanceCriteria != nil && c.RevisionRun != nil {
		return c, ledger.ErrConflict
	}
	merged, err := workv2.RebaseFields(prev, workv2.RebaseBase{
		Title:              c.Base.Title,
		Description:        c.Base.Description,
		AcceptanceCriteria: c.Base.AcceptanceCriteria,
		ReviewRequired:     c.Base.ReviewRequired,
	}, workv2.RebasePatch{
		Title:              c.Title,
		Description:        c.Description,
		AcceptanceCriteria: c.AcceptanceCriteria,
		ReviewRequired:     c.ReviewRequired,
		OverwriteConflicts: c.OverwriteConflicts,
	})
	if err != nil {
		return c, mapWorkV2Error(err)
	}
	c.Title = merged.Title
	c.Description = merged.Description
	c.AcceptanceCriteria = merged.AcceptanceCriteria
	c.ReviewRequired = merged.ReviewRequired
	c.ExpectedVersion = prev.Version
	return c, nil
}

func applyWorkV2EditAcceptance(tx *store.WorkV2Tx, prev work.ItemV2, next *work.ItemV2, c EditWorkV2) (bool, error) {
	if c.AcceptanceCriteria == nil {
		return false, nil
	}
	if !c.Person && c.RevisionRun == nil && (strings.TrimSpace(prev.AcceptanceCriteria) != "" ||
		(prev.Phase != work.PhaseAssigned && prev.Phase != work.PhaseImplementing)) {
		return false, work.RefuseV2("acceptance_not_agent_editable",
			"An agent Session may write missing acceptance criteria once, before verification; later revisions belong to the person.")
	}
	switch prev.Phase {
	case work.PhaseMerging, work.PhaseDeploying, work.PhaseDone:
		return false, work.RefuseV2("acceptance_locked", "Acceptance criteria are locked once work enters merging.")
	}
	if c.RevisionRun != nil {
		if err := revisionRunGate(tx, prev, c); err != nil {
			return false, err
		}
	}
	if c.RevisionRun != nil && strings.TrimSpace(*c.AcceptanceCriteria) == "" {
		return false, work.RefuseV2("acceptance_required", "The replacement acceptance Markdown cannot be blank.")
	}
	if err := validateWorkV2Acceptance(*c.AcceptanceCriteria); err != nil {
		return false, err
	}
	changed := work.SetAcceptance(next, *c.AcceptanceCriteria)
	if changed && prev.Phase == work.PhaseVerifying {
		next.Phase = work.PhaseImplementing
		next.Condition, next.UserAction, next.DecisionID = "", "", ""
	}
	return changed, nil
}

func applyWorkV2EditConditionAndWaiting(tx *store.WorkV2Tx, prev work.ItemV2, next *work.ItemV2, c EditWorkV2) error {
	if c.Condition != nil {
		if !c.Condition.Valid() {
			return work.RefuseV2("invalid_condition", "That condition is not part of the work lifecycle.")
		}
		if !c.Person && !c.Condition.AgentOwned() {
			return work.RefuseV2("condition_not_agent_owned", "The Agent may set only blocked or waiting_user.")
		}
		next.Condition = *c.Condition
		if next.Condition != work.ConditionWaitingUser {
			next.UserAction, next.DecisionID = "", ""
		}
	}
	if c.ReviewRequired != nil {
		if !c.Person {
			return workV2Error(http.StatusForbidden, "review_required_person_only",
				"Only the person decides whether a Feature needs independent review; the Agent follows their switch.")
		}
		if err := work.ReviewRequiredApplies(prev.Kind, *c.ReviewRequired); err != nil {
			return err
		}
		next.ReviewRequired = *c.ReviewRequired
	}
	if c.UserAction != nil {
		next.UserAction = strings.TrimSpace(*c.UserAction)
		if len(next.UserAction) > workV2UserActionLimit {
			return work.RefuseV2("user_action_too_large", "The requested user action is at most 8 KiB.")
		}
	}
	if c.DecisionID != nil {
		next.DecisionID = strings.TrimSpace(*c.DecisionID)
		if next.DecisionID != "" {
			if next.Condition != work.ConditionWaitingUser {
				return work.RefuseV2("decision_requires_waiting_user", "A decision_id belongs to the waiting_user condition.")
			}
			if err := linkableDecision(tx, prev, next.DecisionID); err != nil {
				return err
			}
			if c.UserAction == nil {
				next.UserAction = ""
			}
		}
	}
	if c.Condition != nil || c.UserAction != nil || c.DecisionID != nil {
		agentWait := !c.Person && next.Condition == work.ConditionWaitingUser
		switch {
		case agentWait && next.DecisionID == "" && (c.Condition != nil || next.UserAction != ""):
			return workV2Error(http.StatusUnprocessableEntity, "waiting_user_requires_decision",
				"An Agent waits on the person through a decision, not free text: open one with POST /v1/orchestrator/decisions "+
					"(work_id of this item, 2 to 4 options, a default and a due), then edit this item with condition "+
					"waiting_user and its decision_id.")
		case next.Condition == work.ConditionWaitingUser && next.UserAction == "" && next.DecisionID == "":
			return work.RefuseV2("user_action_required", "Say exactly what the person needs to do while waiting for them.")
		case next.Condition != work.ConditionWaitingUser && next.UserAction != "":
			return work.RefuseV2("user_action_requires_waiting_user", "A requested user action belongs to the waiting_user condition.")
		}
	}
	return nil
}

func (w *WorkSystemV2) Edit(ctx context.Context, id string, c EditWorkV2, file WorkV2Filer) (WorkV2View, error) {
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if c.Base != nil {
			if !c.Person {
				return workV2Error(http.StatusBadRequest, "base_person_only", "Only the person's editor sends a base; a Session edits by version.")
			}
			if c, err = rebaseWorkV2Edit(prev, c); err != nil {
				return err
			}
		}
		if !VersionHolds(c.ExpectedVersion, prev.Version) {
			return ledger.ErrConflict
		}
		if err := agentEdit(prev, c); err != nil {
			return err
		}
		next := prev
		if c.Title != nil {
			next.Title = strings.TrimSpace(*c.Title)
		}
		if c.Description != nil {
			next.Description = strings.TrimSpace(*c.Description)
		}
		acceptanceChanged, err := applyWorkV2EditAcceptance(tx, prev, &next, c)
		if err != nil {
			return err
		}
		if err := validateWorkV2Text(next.Title, next.Description); err != nil {
			return err
		}
		if next.Title == "" || next.Description == "" {
			return work.RefuseV2("content_required", "Title and description cannot be blank.")
		}
		if err := applyWorkV2EditConditionAndWaiting(tx, prev, &next, c); err != nil {
			return err
		}
		next.UpdatedAt = w.now()
		if acceptanceChanged {
			if err := w.InvalidateVerificationAuthorization(tx, prev, next, "acceptance_changed"); err != nil {
				return err
			}
		}
		actor := c.Actor
		event := map[string]any{"title": c.Title != nil,
			"description": c.Description != nil, "acceptance": acceptanceChanged,
			"acceptance_version": next.AcceptanceVersion, "acceptance_digest": next.AcceptanceDigest,
			"verification_authorization_invalidated": acceptanceChanged,
			"condition":                              c.Condition, "user_action": c.UserAction != nil}
		if c.DecisionID != nil {
			event["decision_id"] = next.DecisionID
		}
		if c.ReviewRequired != nil {
			event["review_required"] = next.ReviewRequired
		}
		if c.RevisionRun != nil {
			actor = c.RevisionRun.Actor()
			event["acceptance_source"] = map[string]any{"run": c.RevisionRun.Evidence(), "excerpt": c.RevisionRun.Excerpt}
		}
		if err := tx.Items().PutItem(prev, next, "item.edited", actor, payload(event)); err != nil {
			return err
		}
		next.Version++
		out = WorkV2View{Item: next}
		if file != nil {
			if k, a, ok := file(out); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

type ConvertKindV2 struct {
	ExpectedVersion int64
	Kind            work.Kind
	Actor           string
}

// ConvertKind lets a person move work between planning and execution before
// implementation starts. An assigned owner is released in the same transaction;
// the item keeps its identity, content, attachments and history.
func (w *WorkSystemV2) ConvertKind(ctx context.Context, id string, c ConvertKindV2, file WorkV2Filer) (WorkV2View, error) {
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if !VersionHolds(c.ExpectedVersion, prev.Version) {
			return ledger.ErrConflict
		}
		if prev.Phase.Terminal() {
			return work.RefuseV2("item_terminal", "A completed or cancelled item cannot be converted.")
		}
		if prev.Kind == work.KindPlan {
			if !c.Kind.Executable() {
				return work.RefuseV2("conversion_kind_not_executable", "Convert a Plan to an epic, feature, refactor, or issue.")
			}
		} else if (prev.Kind != work.KindEpic && !prev.Kind.FeatureLike()) || c.Kind != work.KindPlan {
			return work.RefuseV2("conversion_kind_invalid", "Convert an epic, feature, or refactor to a Plan, or a Plan to executable work.")
		}
		if (prev.Phase != work.PhaseCreated && prev.Phase != work.PhaseAssigned) || prev.ParentID != "" {
			return work.RefuseV2("item_not_convertible", "Only a top-level item that has not entered implementation can be converted.")
		}
		if prev.Phase == work.PhaseAssigned && prev.OwnerSession == "" {
			return work.RefuseV2("item_not_convertible", "The assigned item has no current owner; refresh it before converting.")
		}
		if pending, err := tx.Assignments().PendingAssignment(id); err != nil {
			return err
		} else if pending.ID != "" {
			return work.RefuseV2("assignment_pending", "A new Session is still opening for this item; wait for that assignment to finish before converting.")
		}
		if prev.Kind == work.KindEpic {
			if children, _, err := tx.Items().Children(id); err != nil {
				return err
			} else if children != 0 {
				return work.RefuseV2("epic_has_children", "An Epic with child items cannot become a Plan.")
			}
		}
		next := prev
		if prev.OwnerSession != "" {
			a, err := tx.Assignments().ActiveAssignment(id)
			if err != nil {
				return err
			}
			if a.ID == "" || a.SessionID != prev.OwnerSession {
				return work.RefuseV2("assignment_changed", "The current assignment changed; refresh the item before converting.")
			}
			a.State, a.ReleasedAt, a.UpdatedAt = "released", w.now(), w.now()
			if err := tx.Assignments().UpdateAssignment(a); err != nil {
				return err
			}
			next.OwnerSession, next.Phase, next.Condition, next.UserAction, next.DecisionID = "", work.PhaseCreated, "", "", ""
		}
		next.Kind = c.Kind
		// The review switch is a Feature's or Refactor's alone; it does not
		// follow the item into another kind.
		if !next.Kind.FeatureLike() {
			next.ReviewRequired = false
		}
		next.UpdatedAt = w.now()
		if err := tx.Items().PutItem(prev, next, "item.converted", c.Actor, payload(map[string]string{
			"from": string(prev.Kind), "to": string(next.Kind), "previous_session": prev.OwnerSession,
		})); err != nil {
			return err
		}
		next.Version++
		out = WorkV2View{Item: next}
		if file != nil {
			if k, a, ok := file(out); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}
