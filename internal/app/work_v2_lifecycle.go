package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type AdvanceWorkV2 struct {
	ExpectedVersion int64
	SessionID       string
	Next            work.Phase
	Verification    string
	Landing         *VerifiedLandingV2
	// NoLandingReason is why merging -> deploying rests on no landing at
	// all: work with no code (work.NoLandingGate).
	NoLandingReason    string
	Deployment         string
	NoDeploymentReason string
	Actor              string
	Effects            []ledger.Effect
	// Candidate is required only for implementing -> verifying on a cycle
	// whose verify snapshot is on. The HTTP adapter constructs it from a
	// registered, exact, tracked-clean same-Project worktree.
	Candidate *contract.WorkGateCandidateReceipt
	RoundID   string
	AttemptID string
	// Finish marks a step taken by Finish, in the item's history.
	Finish bool
}

// VerifiedLandingV2 is a Git reading made by the HTTP adapter, never the
// owning Agent's unverified spelling. Direct Session ownership has no broker
// task, so this is its equivalent durable receipt: one resolved commit is on
// both the local target and the repository's remote-tracking target.
type VerifiedLandingV2 struct {
	Commit       string `json:"commit"`
	Target       string `json:"target"`
	TargetCommit string `json:"target_commit"`
	Remote       string `json:"remote"`
	RemoteCommit string `json:"remote_commit"`
	// Repository is the other catalog Project's path when the work landed
	// outside the item's own Project — a backend item whose change was a
	// frontend commit. Empty means the item's Project.
	Repository string `json:"repository,omitempty"`
}

func (l *VerifiedLandingV2) complete() bool {
	return l != nil && l.Commit != "" && l.Target != "" && l.TargetCommit != "" &&
		l.Remote != "" && l.RemoteCommit != ""
}

func (w *WorkSystemV2) Advance(ctx context.Context, id string, c AdvanceWorkV2, file WorkV2Filer) (WorkV2View, error) {
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if !VersionHolds(c.ExpectedVersion, prev.Version) {
			return ledger.ErrConflict
		}
		next, effectIDs, err := w.advanceTx(tx, id, prev, c)
		if err != nil {
			return err
		}
		out = WorkV2View{Item: next, EffectIDs: effectIDs}
		if file != nil {
			if k, ans, ok := file(out); ok {
				return tx.CompleteReceipt(k, ans)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

func collectAdvanceLandingEvidence(tx *store.WorkV2Tx, id string, c AdvanceWorkV2) (bool, []string, error) {
	rows, err := tx.Items().Tasks(id)
	if err != nil {
		return false, nil, err
	}
	facts, unknown := Facts(rows)
	if unknown > 0 {
		return false, nil, evidenceUnknown(unreadableTask(rows))
	}
	hasLanding := c.Landing.complete()
	if strings.TrimSpace(c.NoLandingReason) != "" {
		if c.Next != work.PhaseDeploying {
			return false, nil, work.RefuseV2("invalid_landing_evidence",
				"--no-landing-reason is evidence for moving to deploying only.")
		}
		if err := work.NoLandingGate(c.NoLandingReason, c.Landing != nil, facts); err != nil {
			return false, nil, err
		}
		hasLanding = true
	}
	var landedTasks []string
	for _, f := range facts {
		if work.OutcomeOf(f) == work.OutcomeLanded {
			hasLanding = true
			landedTasks = append(landedTasks, f.Task)
		}
	}
	return hasLanding, landedTasks, nil
}

func (w *WorkSystemV2) verifyAdvanceGates(tx *store.WorkV2Tx, id string, prev work.ItemV2, c AdvanceWorkV2, hasLanding bool) error {
	hasVerification := strings.TrimSpace(c.Verification) != ""
	var authorization ledger.WorkGateAuthorization
	var err error
	if prev.Phase == work.PhaseVerifying && c.Next == work.PhaseMerging && prev.VerifyGate {
		authorization, err = w.authorizeVerification(tx, prev)
		if err != nil {
			return err
		}
		hasVerification = true
	}
	if prev.Phase == work.PhaseMerging && c.Next == work.PhaseDeploying && prev.VerifyGate {
		authorization, err = w.authorizeVerification(tx, prev)
		if err != nil {
			return err
		}
		if c.Landing == nil || c.Landing.Commit != authorization.CandidateCommit {
			return work.RefuseV2("verified_candidate_mismatch",
				"The landing commit must be the exact candidate authorized by the current PASS or override.")
		}
	}
	if err := work.AgentTransition(prev, c.Next, hasVerification, hasLanding,
		strings.TrimSpace(c.Deployment) != "", strings.TrimSpace(c.NoDeploymentReason) != ""); err != nil {
		return err
	}
	if c.Next == work.PhaseVerifying && prev.GateNeedsAcceptance() && strings.TrimSpace(prev.AcceptanceCriteria) == "" {
		return work.RefuseV2("acceptance_required", "Write acceptance criteria before verification begins.")
	}
	if prev.Kind == work.KindEpic || prev.Kind.FeatureLike() {
		plans, err := tx.Documents().PlanDocuments(id)
		if err != nil {
			return err
		}
		review, err := latestPlanReview(tx, plans)
		if err != nil {
			return err
		}
		if err := work.PlanningGate(prev, c.Next, plans, review); err != nil {
			return err
		}
		if prev.Kind == work.KindEpic && c.Next == work.PhaseDone {
			_, open, err := tx.Items().Children(id)
			if err != nil {
				return err
			}
			if err := work.EpicDoneGate(prev, c.Next, open); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *WorkSystemV2) queueAdvanceVerificationRound(tx *store.WorkV2Tx, id string, prev work.ItemV2, c AdvanceWorkV2) error {
	if prev.Kind == work.KindEpic {
		_, open, err := tx.Items().Children(id)
		if err != nil {
			return err
		}
		if open != 0 {
			return work.RefuseV2Raw("epic_children_open",
				fmt.Sprintf("Finish or cancel every Epic child before its final Reality Checker round; %d remain open.", open))
		}
	}
	active, err := tx.Assignments().ActiveAssignment(id)
	if err != nil {
		return err
	}
	candidate := c.Candidate
	if candidate == nil || c.RoundID == "" || c.AttemptID == "" || active.ID == "" ||
		candidate.AssignmentID != active.ID || candidate.OwnerSessionID != c.SessionID ||
		candidate.Cycle != prev.Cycle || candidate.CriteriaVersion != prev.AcceptanceVersion ||
		candidate.CriteriaDigest != prev.AcceptanceDigest || candidate.Commit == "" || candidate.Tree == "" {
		return work.RefuseV2Raw("verification_candidate_required",
			"Entering verification needs this Session's exact candidate receipt for the active assignment, cycle and "+
				"acceptance digest; none matches. From this Session's worktree, with the candidate committed, run "+
				"`clawdline item phase "+id+" verifying`: it registers the worktree, branch and HEAD commit itself.")
	}
	persona, err := tx.Gates().WorkGateCheckerPersona(prev)
	if err != nil {
		return err
	}
	now := w.now()
	round := contract.WorkGateRound{ID: c.RoundID, ItemID: id, Cycle: prev.Cycle,
		Acceptance: contract.WorkGateAcceptance{Criteria: prev.AcceptanceCriteria,
			Version: prev.AcceptanceVersion, Digest: prev.AcceptanceDigest},
		Candidate: *candidate, CheckerPersona: persona, State: contract.WorkGateRoundStateQueued,
		CreatedAt: now.Unix(), UpdatedAt: now.Unix(), Attempts: []contract.WorkGateAttempt{{
			ID: c.AttemptID, RoundID: c.RoundID, Attempt: 0, State: contract.WorkGateAttemptStateQueued,
			CreatedAt: now.Unix(), UpdatedAt: now.Unix(),
		}}}
	return tx.Gates().CreateWorkGateRound(round, prev.CycleBaseCommit)
}

func ensureWorkV2StepsClosed(tx *store.WorkV2Tx, id string) error {
	steps, err := tx.Items().Steps(id)
	if err != nil {
		return err
	}
	incomplete := 0
	for _, step := range steps {
		if step.Open() {
			incomplete++
		}
	}
	if incomplete > 0 {
		return work.RefuseV2Raw("steps_incomplete", fmt.Sprintf("Complete or cancel all item TODOs before closing this work; %d remain.", incomplete))
	}
	return nil
}

// advanceTx moves prev one phase on inside tx, through every gate the phase
// route has, and answers the item as written. Advance and Finish both use it,
// so a step Finish takes is the step `item phase` would have taken.
func (w *WorkSystemV2) advanceTx(tx *store.WorkV2Tx, id string, prev work.ItemV2, c AdvanceWorkV2) (work.ItemV2, []int64, error) {
	if strings.TrimSpace(c.SessionID) == "" {
		return work.ItemV2{}, nil, agentItemWrite(prev, c.SessionID, "advance")
	}
	hasLanding, landedTasks, err := collectAdvanceLandingEvidence(tx, id, c)
	if err != nil {
		return work.ItemV2{}, nil, err
	}
	if err := w.verifyAdvanceGates(tx, id, prev, c, hasLanding); err != nil {
		return work.ItemV2{}, nil, err
	}
	if prev.Phase == work.PhaseImplementing && c.Next == work.PhaseVerifying && prev.VerifyGate {
		if err := w.queueAdvanceVerificationRound(tx, id, prev, c); err != nil {
			return work.ItemV2{}, nil, err
		}
	}
	if c.Next == work.PhaseDone {
		if err := ensureWorkV2StepsClosed(tx, id); err != nil {
			return work.ItemV2{}, nil, err
		}
	}
	now := w.now()
	next := prev
	next.Phase, next.Condition, next.UserAction, next.UpdatedAt, next.DecisionID = c.Next, "", "", now, ""
	if c.Next == work.PhaseDone {
		next.ClosedAt, next.OwnerSession = now, ""
		a, err := tx.Assignments().ActiveAssignment(id)
		if err != nil {
			return work.ItemV2{}, nil, err
		}
		if a.ID != "" {
			a.State, a.ReleasedAt, a.UpdatedAt = "released", now, now
			if err := tx.Assignments().UpdateAssignment(a); err != nil {
				return work.ItemV2{}, nil, err
			}
		}
	}
	change := map[string]any{
		"from": prev.Phase, "to": c.Next, "verification": c.Verification,
		"deployment": c.Deployment, "no_deployment_reason": c.NoDeploymentReason}
	if c.Next == work.PhaseDeploying && c.Landing.complete() {
		// The proof is the broker's record, written in this transaction; the
		// event names it and keeps no copy (D01). Events written before this
		// carry a `landing` copy instead, and are read as they are.
		repo := c.Landing.Repository
		if repo == "" {
			repo = prev.ProjectPath
		}
		recorded, err := tx.Landings().RecordRootLanding(ledger.RootLanding{WorkID: id, SessionID: c.SessionID, Repository: repo,
			Target: c.Landing.Target, Commit: c.Landing.Commit, TargetCommit: c.Landing.TargetCommit,
			Remote: c.Landing.Remote, RemoteCommit: c.Landing.RemoteCommit, RecordedAt: now})
		if err != nil {
			return work.ItemV2{}, nil, err
		}
		change["landing_id"] = recorded.ID
	}
	if c.Next == work.PhaseDeploying && strings.TrimSpace(c.NoLandingReason) != "" {
		change["no_landing_reason"] = c.NoLandingReason
	}
	if c.Next == work.PhaseDeploying && len(landedTasks) > 0 {
		// The broker's landings this step rested on, so the item's own
		// history says which merge moved it, whoever typed the command.
		change["landed_tasks"] = landedTasks
	}
	if c.Finish {
		change["finish"] = true
	}
	if err := tx.Items().PutItem(prev, next, "item.phase_changed", c.Actor, payload(change)); err != nil {
		return work.ItemV2{}, nil, err
	}
	next.Version++
	var effectIDs []int64
	if c.Next == work.PhaseDone {
		for _, effect := range c.Effects {
			id, err := tx.AddEffect(effect)
			if err != nil {
				return work.ItemV2{}, nil, err
			}
			effectIDs = append(effectIDs, id)
		}
	}
	return next, effectIDs, nil
}

// FinishWorkV2 is one `item finish`: the evidence for every phase still
// ahead of the item, given once. Verification is needed only where no gate's
// PASS stands in for it; Landing only where no bound task's landing does.
type FinishWorkV2 struct {
	ExpectedVersion    int64
	SessionID          string
	Verification       string
	Landing            *VerifiedLandingV2
	NoLandingReason    string
	Deployment         string
	NoDeploymentReason string
	Actor              string
	Effects            []ledger.Effect
}

// finishNext is the phase each step of Finish moves to, keyed by the phases
// it may start from: the line `item phase` walks after implementing.
var finishNext = map[work.Phase]work.Phase{
	work.PhaseImplementing: work.PhaseVerifying,
	work.PhaseVerifying:    work.PhaseMerging,
	work.PhaseMerging:      work.PhaseDeploying,
	work.PhaseDeploying:    work.PhaseDone,
}

// Finish walks an item from where it stands to done in one transaction, each
// step through advanceTx — the same owner check, planning gate, verification
// gate, landing rule, step check and deployment rule `item phase` applies —
// and writes one item.phase_changed per step, so the history reads as if the
// four commands had been typed. Any step refused refuses the whole: nothing is
// written, and the refusal names the step that was missing its evidence.
//
// Idempotent at its end: an item already done is answered as it stands and
// nothing is written — no event, no second completion effect — whatever key
// the request carries. A request replayed with its Idempotency-Key is answered
// from its receipt before this runs. A cancelled item is refused.
func (w *WorkSystemV2) Finish(ctx context.Context, id string, c FinishWorkV2, file WorkV2Filer) (WorkV2View, error) {
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		cur, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if cur.Phase == work.PhaseDone {
			out = WorkV2View{Item: cur}
			if file != nil {
				if k, ans, ok := file(out); ok {
					return tx.CompleteReceipt(k, ans)
				}
			}
			return nil
		}
		if !VersionHolds(c.ExpectedVersion, cur.Version) {
			return ledger.ErrConflict
		}
		if _, ok := finishNext[cur.Phase]; !ok {
			if cur.Phase.Terminal() {
				return work.RefuseV2("item_terminal", "A person must reopen terminal work.")
			}
			return work.RefuseV2Raw("finish_not_started",
				"Finish moves an item from implementing onward; this one is "+string(cur.Phase)+". Move it to implementing first.")
		}
		var effectIDs []int64
		for cur.Phase != work.PhaseDone {
			step := AdvanceWorkV2{ExpectedVersion: cur.Version, SessionID: c.SessionID, Next: finishNext[cur.Phase],
				Actor: c.Actor, Finish: true}
			switch step.Next {
			case work.PhaseMerging:
				step.Verification = c.Verification
			case work.PhaseDeploying:
				step.Landing, step.NoLandingReason = c.Landing, c.NoLandingReason
			case work.PhaseDone:
				step.Deployment, step.NoDeploymentReason, step.Effects = c.Deployment, c.NoDeploymentReason, c.Effects
			}
			next, ids, err := w.advanceTx(tx, id, cur, step)
			if err != nil {
				return finishRefusal(cur.Phase, step.Next, err)
			}
			cur, effectIDs = next, append(effectIDs, ids...)
		}
		out = WorkV2View{Item: cur, EffectIDs: effectIDs}
		if file != nil {
			if k, ans, ok := file(out); ok {
				return tx.CompleteReceipt(k, ans)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

// finishRefusal names what Finish lacked where advanceTx says only that the
// recorded evidence does not allow the move: which of the three notes, given
// once to Finish, the step needed.
func finishRefusal(from, to work.Phase, err error) error {
	refusal, ok := work.AsRefusalV2(err)
	if !ok || refusal.Code != "invalid_transition" {
		return err
	}
	switch to {
	case work.PhaseMerging:
		return work.RefuseV2Raw("verification_required",
			"Moving "+string(from)+" to merging needs --verification: what was run to verify and what it showed.")
	case work.PhaseDeploying:
		return work.RefuseV2("landing_required", LandingRequiredMessage)
	case work.PhaseDone:
		return work.RefuseV2("deployment_required",
			"Closing needs --deployment (what was deployed, where, which version) or --no-deployment-reason, as this item's deployment policy says.")
	}
	return err
}

// LandingRequiredMessage is what a step into deploying with no landing is
// told, by Finish and by the transport that spells a landing for it.
const LandingRequiredMessage = "No landing is recorded for this item: no task bound to it has landed, no --commit was given, " +
	"and no --no-landing-reason says it has no code."

// BoundLandingV2 is one landed broker task bound to an item: what it landed
// and where, as the broker recorded it.
type BoundLandingV2 struct {
	Task       string
	Target     string
	Commit     string
	Repository string
}

// FinishFactsV2 is what the transport reads before Finish to spell a landing
// the root did not type: the gate's authorized candidate, when the item has a
// verification gate, and the landings of the tasks bound to it.
type FinishFactsV2 struct {
	Item work.ItemV2
	// Candidate is the commit the current PASS or override authorized; empty
	// when the item has no verification gate or no current authorization.
	Candidate string
	Landings  []BoundLandingV2
	// Pending is the bound tasks whose landing is still pending: what the
	// broker's detector may be asked about before the step is taken.
	Pending []string
}

// FinishFacts reads FinishFactsV2. It writes nothing. A bound task that cannot
// be decoded refuses with evidence_unknown, because the landing it might hold
// cannot be told from no landing.
func (w *WorkSystemV2) FinishFacts(ctx context.Context, id string) (FinishFactsV2, error) {
	var out FinishFactsV2
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		item, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		out.Item = item
		rows, err := tx.Items().Tasks(id)
		if err != nil {
			return err
		}
		for _, row := range rows {
			r, err := brokerstate.Decode(row.Record)
			if err != nil {
				return evidenceUnknown(row.ID)
			}
			l := r.Landing
			if l != nil && l.State == model.LandingPending {
				out.Pending = append(out.Pending, r.ID)
			}
			if l == nil || (l.State != model.LandingLanded && l.State != model.LandingIncorporated) {
				continue
			}
			repo := l.Repo
			if repo == "" && r.Worktree != nil {
				repo = r.Worktree.Repository
			}
			out.Landings = append(out.Landings, BoundLandingV2{Task: r.ID, Target: l.Target, Commit: l.Commit, Repository: repo})
		}
		if item.VerifyGate {
			a, err := tx.Gates().WorkGateAuthorization(item)
			switch {
			case err == nil:
				out.Candidate = a.CandidateCommit
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

func (w *WorkSystemV2) Cancel(ctx context.Context, id string, expected int64, actor, reason string, file WorkV2Filer) (WorkV2View, error) {
	if strings.TrimSpace(reason) == "" {
		return WorkV2View{}, workV2Error(http.StatusBadRequest, "reason_required", "Cancellation needs a reason.")
	}
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if prev.Version != expected {
			return ledger.ErrConflict
		}
		if prev.Phase.Terminal() {
			return work.RefuseV2("item_terminal", "This item is already terminal.")
		}
		now := w.now()
		if a, err := tx.Assignments().ActiveAssignment(id); err != nil {
			return err
		} else if a.ID != "" {
			a.State, a.ReleasedAt, a.UpdatedAt = "released", now, now
			if err := tx.Assignments().UpdateAssignment(a); err != nil {
				return err
			}
		}
		next := prev
		next.Phase, next.OwnerSession, next.Condition, next.UserAction, next.DecisionID = work.PhaseCancelled, "", "", "", ""
		next.ClosedAt, next.UpdatedAt = now, now
		if err := tx.Items().PutItem(prev, next, "item.cancelled", actor, payload(map[string]string{"reason": reason})); err != nil {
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

// workV2PersonCompletion is the event a person's manual completion writes.
// ReopenIncomplete reads it to refuse an Agent retracting that completion.
const workV2PersonCompletion = "item.completed"

// Complete is the person's override that closes an item as done. Unlike an
// Agent's Advance it asks for no verification, landing or deployment evidence
// and does not refuse on open steps; it records how many were open instead.
// It works from any non-terminal phase, owned or not.
func (w *WorkSystemV2) Complete(ctx context.Context, id string, expected int64, actor, note string, file WorkV2Filer) (WorkV2View, error) {
	note = strings.TrimSpace(note)
	if len(note) > workV2CompletionReasonLimit {
		return WorkV2View{}, workV2Error(http.StatusRequestEntityTooLarge, "note_too_large",
			"A completion note is at most 8 KiB.")
	}
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if prev.Version != expected {
			return ledger.ErrConflict
		}
		if prev.Phase.Terminal() {
			return work.RefuseV2("item_terminal", "This item is already terminal.")
		}
		steps, err := tx.Items().Steps(id)
		if err != nil {
			return err
		}
		open := 0
		for _, step := range steps {
			if step.Open() {
				open++
			}
		}
		now := w.now()
		if a, err := tx.Assignments().ActiveAssignment(id); err != nil {
			return err
		} else if a.ID != "" {
			a.State, a.ReleasedAt, a.UpdatedAt = "released", now, now
			if err := tx.Assignments().UpdateAssignment(a); err != nil {
				return err
			}
		}
		next := prev
		next.Phase, next.OwnerSession, next.Condition, next.UserAction, next.DecisionID = work.PhaseDone, "", "", "", ""
		next.ClosedAt, next.UpdatedAt = now, now
		if err := tx.Items().PutItem(prev, next, workV2PersonCompletion, actor, payload(map[string]any{
			"from": prev.Phase, "open_steps": open, "note": note})); err != nil {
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

func (w *WorkSystemV2) Reopen(ctx context.Context, id string, expected int64, actor string, file WorkV2Filer) (WorkV2View, error) {
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if prev.Version != expected {
			return ledger.ErrConflict
		}
		if !prev.Phase.Terminal() {
			return work.RefuseV2("item_not_terminal", "Only completed or cancelled work is reopened.")
		}
		next := prev
		next.Phase, next.Condition, next.UserAction, next.OwnerSession, next.DecisionID = work.PhaseCreated, work.ConditionOwnerRequired, "", "", ""
		next.ClosedAt, next.UpdatedAt, next.Cycle = time.Time{}, w.now(), prev.Cycle+1
		next.GateSnapshotCycle, next.GateSnapshotAt, next.PlanningGate, next.VerifyGate = 0, time.Time{}, false, false
		next.CycleBaseCommit = ""
		if err := tx.Items().PutItem(prev, next, "item.reopened", actor, payload(map[string]int64{"cycle": next.Cycle})); err != nil {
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

// AgentReopenWorkV2 is the narrow correction path for a Session that has just
// declared its own item done and then learns from the person that the result is
// still incomplete. It is deliberately separate from person-owned reopening:
// an Agent cannot reverse a cancellation or take somebody else's completion.
type AgentReopenWorkV2 struct {
	ExpectedVersion int64
	SessionID       string
	Reason          string
}

func (w *WorkSystemV2) ReopenIncomplete(ctx context.Context, id string, c AgentReopenWorkV2,
	file WorkV2Filer) (WorkV2View, error) {
	c.SessionID, c.Reason = strings.TrimSpace(c.SessionID), strings.TrimSpace(c.Reason)
	if c.Reason == "" {
		return WorkV2View{}, workV2Error(http.StatusBadRequest, "reason_required",
			"Retracting a completion needs the concrete fact that remains unfinished.")
	}
	if len(c.Reason) > workV2CompletionReasonLimit {
		return WorkV2View{}, workV2Error(http.StatusRequestEntityTooLarge, "reason_too_large",
			"A completion-correction reason is at most 8 KiB.")
	}
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if !VersionHolds(c.ExpectedVersion, prev.Version) {
			return ledger.ErrConflict
		}
		if prev.Phase != work.PhaseDone {
			return work.RefuseV2("item_not_done", "Only completed work can have its completion retracted by an Agent.")
		}
		completed, err := tx.Assignments().LatestAssignment(id)
		if err != nil {
			return err
		}
		if c.SessionID == "" || completed.SessionID != c.SessionID || completed.State != "released" ||
			completed.ReleasedAt.IsZero() || !completed.ReleasedAt.Equal(prev.ClosedAt) {
			return work.RefuseV2("not_completing_session",
				"Only the Session that recorded this completion may retract it after user feedback.")
		}
		// A person's completion releases the assignment at ClosedAt too, so
		// the assignment ledger alone cannot tell it from the Session's own;
		// the event that closed the item can.
		if closing, _, err := tx.Items().LatestEventOf(id, "item.phase_changed", workV2PersonCompletion); err != nil {
			return err
		} else if closing == workV2PersonCompletion {
			return work.RefuseV2("not_completing_session",
				"A person completed this item; only a person may reopen it.")
		}
		active, err := tx.Assignments().ActiveAssignment(id)
		if err != nil {
			return err
		}
		if active.ID != "" {
			return work.RefuseV2("item_already_assigned", "Completed work already has an active assignment.")
		}
		now := w.now()
		assignment := work.AssignmentV2{ID: newWorkID(), WorkID: id, Mode: "existing_session",
			SessionID: c.SessionID, TerminalID: completed.TerminalID, Assistant: completed.Assistant,
			Model: completed.Model, State: "active", HumanActor: c.SessionID,
			RootAssignment: completed.RootAssignment, CreatedAt: now, UpdatedAt: now}
		if err := tx.Assignments().CreateAssignment(assignment); err != nil {
			return err
		}
		next := prev
		next.Phase, next.Condition, next.UserAction, next.DecisionID = work.PhaseImplementing, "", "", ""
		next.OwnerSession, next.ClosedAt, next.UpdatedAt = c.SessionID, time.Time{}, now
		next.Cycle = prev.Cycle + 1
		// A completion correction is the same responsibility resumed immediately:
		// keep its gate mode, but bind it to the new cycle and make any earlier
		// verification authorization unusable.
		next.GateSnapshotCycle = next.Cycle
		next.GateSnapshotAt = now
		if err := w.InvalidateVerificationAuthorization(tx, prev, next, "completion_retracted"); err != nil {
			return err
		}
		if err := tx.Items().PutItem(prev, next, "item.completion_retracted", c.SessionID, payload(map[string]any{
			"assignment_id": assignment.ID, "previous_assignment_id": completed.ID,
			"cycle": next.Cycle, "reason": c.Reason, "gate_snapshot_cycle": next.GateSnapshotCycle,
			"planning_gate": next.PlanningGate, "verify_gate": next.VerifyGate,
			"verification_authorization_invalidated": true,
		})); err != nil {
			return err
		}
		next.Version++
		out = WorkV2View{Item: next, Assignments: []work.AssignmentV2{assignment}}
		if file != nil {
			if k, ans, ok := file(out); ok {
				return tx.CompleteReceipt(k, ans)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

type AddStepV2 struct {
	ExpectedVersion  int64
	SessionID, Title string
	Position         int64
}

func (w *WorkSystemV2) AddStep(ctx context.Context, id string, c AddStepV2, file WorkV2Filer) (WorkV2View, error) {
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if !VersionHolds(c.ExpectedVersion, prev.Version) {
			return ledger.ErrConflict
		}
		if err := agentItemWrite(prev, c.SessionID, "add steps to"); err != nil {
			return err
		}
		c.Title = strings.TrimSpace(c.Title)
		if c.Title == "" {
			return work.RefuseV2("step_title_required", "A subtask needs a title.")
		}
		if len(c.Title) > workV2TitleLimit {
			return work.RefuseV2("step_title_too_large", "A subtask title is at most 240 bytes.")
		}
		now := w.now()
		step := work.StepV2{ID: newWorkID(), WorkID: id, Title: c.Title, Position: c.Position, CreatedBy: c.SessionID, CreatedAt: now, Version: 1}
		if err := tx.Items().AddStep(step); err != nil {
			return err
		}
		next := prev
		next.UpdatedAt = now
		if err := tx.Items().PutItem(prev, next, "step.added", c.SessionID, payload(map[string]string{"step_id": step.ID})); err != nil {
			return err
		}
		next.Version++
		out = WorkV2View{Item: next, Steps: []work.StepV2{step}}
		if file != nil {
			if k, a, ok := file(out); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

func (w *WorkSystemV2) CompleteStep(ctx context.Context, id, stepID, session string, expected int64, file WorkV2Filer) (WorkV2View, error) {
	return w.ChangeStep(ctx, id, stepID, session, expected, "complete", "", file)
}

// ChangeStep cancels only outstanding work and restores only cancellations.
// Neither operation turns a cancellation into a completion receipt.
func (w *WorkSystemV2) ChangeStep(ctx context.Context, id, stepID, session string, expected int64, action, reason string, file WorkV2Filer) (WorkV2View, error) {
	reason = strings.TrimSpace(reason)
	if action != "complete" && action != "cancel" && action != "reopen" {
		return WorkV2View{}, work.RefuseV2("invalid_step_action", "Choose complete, cancel or reopen for this subtask.")
	}
	if action == "cancel" {
		if reason == "" {
			return WorkV2View{}, work.RefuseV2("reason_required", "Cancellation needs a reason.")
		}
		if len(reason) > workV2CompletionReasonLimit {
			return WorkV2View{}, work.RefuseV2("reason_too_large", "A cancellation reason is at most 8 KiB.")
		}
	}
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if !VersionHolds(expected, prev.Version) {
			return ledger.ErrConflict
		}
		if err := agentItemWrite(prev, session, "change steps of"); err != nil {
			return err
		}
		step, err := tx.Items().Step(stepID)
		if err != nil || step.WorkID != id {
			return work.RefuseV2("step_not_found", "No such subtask belongs to this item.")
		}
		stepVersion := step.Version
		stepNext := step
		kind := "step.completed"
		switch action {
		case "complete":
			if !step.CancelledAt.IsZero() {
				return work.RefuseV2("step_cancelled", "Restore this cancelled subtask before completing it.")
			}
			stepNext.Done, stepNext.CompletedAt, stepNext.CompletedBy = true, w.now(), session
		case "cancel":
			if step.Done {
				return work.RefuseV2("step_completed", "A completed subtask cannot be cancelled.")
			}
			kind = "step.cancelled"
			if step.CancelledAt.IsZero() {
				stepNext.CancelledAt, stepNext.CancelledBy, stepNext.CancelReason = w.now(), session, reason
			}
		case "reopen":
			if step.Done {
				return work.RefuseV2("step_completed", "Only a cancelled subtask can be restored.")
			}
			kind = "step.reopened"
			stepNext.CancelledAt, stepNext.CancelledBy, stepNext.CancelReason = time.Time{}, "", ""
		}
		if (action == "complete" && !step.Done) || (action == "cancel" && step.CancelledAt.IsZero()) || (action == "reopen" && !step.CancelledAt.IsZero()) {
			if err := tx.Items().PutStep(step, stepNext); err != nil {
				return err
			}
			stepNext.Version++
			step = stepNext
		}
		next := prev
		if step.Version != stepVersion {
			next.UpdatedAt = w.now()
			if err := tx.Items().PutItem(prev, next, kind, session, payload(map[string]string{"step_id": step.ID, "reason": reason})); err != nil {
				return err
			}
			next.Version++
		}
		out = WorkV2View{Item: next, Steps: []work.StepV2{step}}
		if file != nil {
			if k, a, ok := file(out); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

// AnyVersion is the expected version an Agent route sends on when its caller
// named none: the write acts on whatever version the item holds then. A
// person's route never maps to it, so its version stays required.
const AnyVersion int64 = math.MinInt64

// VersionHolds says whether a write expecting expected may act on an item at
// current. Every version the store issues is positive.
func VersionHolds(expected, current int64) bool {
	return expected == AnyVersion || expected == current
}

// AgentExpectedVersion maps an Agent route's optional expected_version: an
// omitted or zero one is AnyVersion, a given one is still compared.
func AgentExpectedVersion(v int64) int64 {
	if v == 0 {
		return AnyVersion
	}
	return v
}

// LinkIssue opts an existing item into issue sync, the person's choice made
// as they assign it (docs/issue-sync.md). A closed item takes no new link.
func (w *WorkSystemV2) LinkIssue(ctx context.Context, id string, target work.IssueTarget, actor string) error {
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		item, err := tx.Items().Item(id)
		if err != nil {
			return err
		}
		if item.Phase.Terminal() {
			return work.RefuseV2("item_terminal", "A closed item is not synced.")
		}
		return tx.Issues().LinkIssue(item, target, actor, w.now())
	})
	return mapWorkV2Error(err)
}
