package beatsvc

import (
	"context"
	"fmt"
	"net/http"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (b *Maintenance) checkLandingCredential(id, hash string, req brokerstate.LandingRequest) error {
	if req.Machine {
		return nil
	}
	switch model.LandingState(req.State) {
	case model.LandingLanded, model.LandingIncorporated, model.LandingNothingToLand:
		return model.Refuse(http.StatusForbidden, "forbidden",
			"Only the orchestrator token may settle a landing on a repository's behalf.")
	}
	if !brokerstate.SecretMatches(hash, req.Secret) {
		return model.Refuse(http.StatusForbidden, "forbidden",
			"Use this task's secret or the orchestrator token.")
	}
	if err := b.tasks.CheckLocalCredential(id, hash); err != nil {
		return brokerstate.CredentialRefusal(err)
	}
	return nil
}

func (b *Maintenance) ApplyLanding(ctx context.Context, id string, req brokerstate.LandingRequest) (brokerstate.Record, error) {
	r, hash, err := b.tasks.Record(ctx, id)
	if err != nil {
		return brokerstate.Record{}, err
	}
	// What the checks below were decided against. The proof asks git, which
	// is slow, so the write re-reads the record and refuses if either of these
	// moved in the meantime — the Swift app's `stale_write`.
	readState := r.State
	readLanding := landingKey(r.Landing)
	if err := b.checkLandingCredential(id, hash, req); err != nil {
		return brokerstate.Record{}, err
	}

	switch model.LandingState(req.State) {
	case model.LandingPending, model.LandingLanded, model.LandingIncorporated, model.LandingAbandoned, model.LandingNothingToLand:
	default:
		return brokerstate.Record{}, model.Refuse(http.StatusBadRequest, "bad_request",
			"state must be pending, landed, incorporated, abandoned, or nothing_to_land.")
	}
	if req.Commit != "" && req.State != string(model.LandingLanded) && req.State != string(model.LandingIncorporated) {
		return brokerstate.Record{}, model.Refuse(http.StatusBadRequest, "bad_request",
			"commit is valid only when state is landed or incorporated.")
	}
	if req.CarrierTask != "" && req.State != string(model.LandingIncorporated) {
		return brokerstate.Record{}, model.Refuse(http.StatusBadRequest, "bad_request",
			"carrier_task is valid only when state is incorporated.")
	}
	if req.Target != "" && req.State == string(model.LandingNothingToLand) {
		return brokerstate.Record{}, model.Refuse(http.StatusBadRequest, "bad_request",
			"target is not valid when state is nothing_to_land.")
	}
	if req.State != string(model.LandingPending) && !r.State.Terminal() {
		return brokerstate.Record{}, model.Refuse(http.StatusConflict, "not_terminal",
			"Only a terminal task can settle its landing obligation.")
	}

	var prev *brokerstate.Landing
	if r.Landing != nil && r.Landing.State != "" {
		held := *r.Landing
		prev = &held
	}
	// Settled is every state but pending: a claim about the repository that
	// stands until it is corrected through its own gate.
	settled := prev != nil && prev.State != model.LandingPending

	next := &brokerstate.Landing{State: model.LandingState(req.State), Target: req.Target, CarrierTask: req.CarrierTask, Note: req.Note}
	// What the branch held when the task ended is this broker's own reading of
	// git at a moment that has passed (LandingSettlement), not a claim the
	// caller is making, so a landing written over it carries it rather than
	// dropping it.
	if prev != nil {
		next.Settlement = prev.Settlement
	}
	// The target is the record's once the root has named one (D19): a
	// request that leaves it out means the one on the record, and one that
	// names another on a settled landing is a different claim.
	if prev != nil && next.Target == "" {
		next.Target = prev.Target
	}
	if prev != nil && prev.State == next.State && next.CarrierTask == "" {
		next.CarrierTask = prev.CarrierTask
	}
	// A note left out of a resend of the same state is the note on the
	// record. Moving to another state starts that state's own sentence.
	if prev != nil && prev.State == next.State && next.Note == "" {
		next.Note = prev.Note
	}
	// A landed or incorporated record is a claim git can later show to be
	// wrong — its delivery reverted on the target, or proved by a broker that
	// could not yet see a revert — and the one way back from it is to
	// pending, through the orchestrator token with a sentence saying why. It
	// is a correction like any other: what it replaced is kept on
	// corrected_from and in a landing.corrected event. Abandoned and
	// nothing_to_land are a root's decisions, not claims about the
	// repository, and stay where they are.
	reopen := settled && next.State == model.LandingPending &&
		(prev.State == model.LandingLanded || prev.State == model.LandingIncorporated)
	if reopen {
		if !req.Machine {
			return brokerstate.Record{}, model.Refuse(http.StatusForbidden, "forbidden",
				"Only the orchestrator token may correct a settled landing back to pending.")
		}
		if req.Note == "" {
			return brokerstate.Record{}, model.Refuse(http.StatusBadRequest, "bad_request",
				"note is required to correct a landing back to pending; it says why the recorded landing was wrong.")
		}
		if next.Target != prev.Target {
			return brokerstate.Record{}, model.RefuseWith(http.StatusConflict, "landing_conflict",
				"This obligation is already settled with a different target. A landing aimed somewhere "+
					"else is another claim rather than a correction of this one; record it against its own task.",
				map[string]any{"field": "target", "stored": prev.Target, "requested": next.Target})
		}
	}
	// A pending landing that was corrected keeps what it was corrected from,
	// and so does the landing that is proved on it later, so the row still
	// shows the claim that was withdrawn; a correction of that one replaces
	// it with its own predecessor, one level as always.
	if prev != nil && prev.State == model.LandingPending && prev.CorrectedFrom != nil {
		next.CorrectedFrom = prev.CorrectedFrom
	}
	if settled && !reopen {
		if prev.State != next.State {
			return brokerstate.Record{}, model.RefuseRaw(http.StatusConflict, "invalid_transition", fmt.Sprintf(
				"This landing is already settled as %s, and a settled landing does not move to another state; "+
					"the record stands. To correct its commit or note, resend the same state: "+
					"`clawdline task land %s %s --commit <sha> --note \"<why>\"`.", prev.State, r.ID, prev.State))
		}
		if (next.State == model.LandingLanded || next.State == model.LandingIncorporated) && next.Target != prev.Target {
			return brokerstate.Record{}, model.RefuseWith(http.StatusConflict, "landing_conflict",
				"This obligation is already settled with a different target. A landing aimed somewhere "+
					"else is another claim rather than a correction of this one; record it against its own task.",
				map[string]any{"field": "target", "stored": prev.Target, "requested": next.Target})
		}
	}

	var head brokerstate.BranchHead
	switch next.State {
	case model.LandingLanded:
		if req.Commit == "" {
			return brokerstate.Record{}, model.Refuse(http.StatusBadRequest, "bad_request",
				"commit is required when state is landed.")
		}
		if next.Target == "" {
			return brokerstate.Record{}, model.Refuse(http.StatusBadRequest, "bad_request",
				"target is required when state is landed.")
		}
		repo := r.Repository
		if r.Worktree != nil && r.Worktree.Repository != "" {
			repo = r.Worktree.Repository
		}
		// The replay is recognised by what git says the commit is, not by
		// its spelling: a short id of the recorded commit is the same claim.
		// It is not proved again — the record stands on the proof it was
		// written with, and a target that has moved on since does not make
		// a resend of it a lie.
		if settled {
			if c, err := b.tasks.Resources.Git.ResolveCommit(ctx, repo, req.Commit); err == nil && c == prev.Commit &&
				next.Note == prev.Note {
				return r, nil
			}
		}
		var proof LandingProof
		proof, head, err = b.ProveDelivery(ctx, r, req.Commit, next.Target)
		if err != nil {
			return brokerstate.Record{}, err
		}
		// The ids git resolved replace the caller's text. A record that keeps
		// what somebody typed is a record that cannot be compared with the
		// repository later.
		next.Commit = proof.Commit
		next.Repo = repo
		next.TargetCommit = proof.TargetCommit
		next.DeliveryHead = proof.DeliveryHead
		next.Base = proof.Base
		next.At = b.tasks.Now()
	case model.LandingIncorporated:
		if req.Commit == "" {
			return brokerstate.Record{}, model.Refuse(http.StatusBadRequest, "bad_request",
				"commit is required when state is incorporated.")
		}
		if next.Target == "" {
			return brokerstate.Record{}, model.Refuse(http.StatusBadRequest, "bad_request",
				"target is required when state is incorporated.")
		}
		if next.CarrierTask == "" && !(req.Equivalent && req.Machine) {
			return brokerstate.Record{}, Unverified(UnverifiedCarrierRequired,
				"incorporated must name the other task whose verified landing carried this delivery.")
		}
		if next.Note == "" {
			return brokerstate.Record{}, model.Refuse(http.StatusBadRequest, "bad_request",
				"note is required when state is incorporated; it records the semantic judgement Git cannot make.")
		}
		if settled && next.CarrierTask == prev.CarrierTask && next.Note == prev.Note {
			repo := LandingRepository(r)
			if c, err := b.tasks.Resources.Git.ResolveCommit(ctx, repo, req.Commit); err == nil && c == prev.Commit {
				return r, nil
			}
		}
		var proof LandingProof
		proof, head, err = b.ProveCarried(ctx, r, next.CarrierTask, req.Commit, next.Target)
		if err != nil {
			return brokerstate.Record{}, err
		}
		next.Commit = proof.Commit
		next.Repo = proof.Repo
		next.TargetCommit = proof.TargetCommit
		next.DeliveryHead = proof.DeliveryHead
		next.Base = proof.Base
		next.At = b.tasks.Now()
	case model.LandingNothingToLand:
		if settled && next.SameAs(*prev) {
			return r, nil
		}
		// A correction of it is held to the same gate as the claim itself.
		if why := b.NothingToLandRefusal(ctx, r); why != "" {
			return brokerstate.Record{}, model.RefuseRaw(http.StatusConflict, "wrote_to_repository",
				"nothing_to_land says this task wrote nothing to land, and "+why+".")
		}
		next.At = b.tasks.Now()
	case model.LandingAbandoned:
		if done, err := b.prepareAbandonedLanding(ctx, r, prev, settled, next, &head); err != nil || done {
			return r, err
		}
	case model.LandingPending:
		if prev != nil && next.SameAs(*prev) {
			return r, nil
		}
	}

	kind := "landing." + req.State
	extra := map[string]any{"landing": string(next.State), "target": next.Target}
	if next.Commit != "" {
		extra["commit"] = next.Commit
	}
	if next.CarrierTask != "" {
		extra["carrier_task"] = next.CarrierTask
	}
	if settled {
		// A correction keeps what it replaced; and when only the words
		// changed, the work landed when it landed, not when it was annotated.
		next.CorrectedFrom = prev.Replaced()
		if prev.Commit == next.Commit && !prev.At.IsZero() {
			next.At = prev.At
		}
		kind = "landing.corrected"
		// The commit pair is the fact; the words it replaced are on the
		// record's corrected_from, and prose is not copied into events.
		extra["previous_commit"] = prev.Commit
	}

	record, _, err := b.tasks.MutateEvent(ctx, id, kind, extra, func(_ ports.BrokerTaskTx, now *brokerstate.Record) ([]ledger.Effect, error) {
		if now.State != readState || landingKey(now.Landing) != readLanding {
			// Another caller wrote this landing while the proof ran. If what
			// it wrote is what this one says, this is a replay of it;
			// anything else was decided against a record that is gone.
			if now.Landing != nil && now.Landing.SameAs(*next) {
				return nil, brokerstate.ErrUnchanged
			}
			return nil, model.Refuse(http.StatusConflict, "stale_write",
				"The landing changed while its target was being verified; retry.")
		}
		now.Landing = next
		// What the proof read of the branch is the delivery now (G17).
		if head.Known && head.Commit != "" && now.Worktree != nil && now.Worktree.Branch == head.Branch {
			now.Worktree.Head = head.Commit
		}
		if now.AssistantOwner != nil && pa.SettledLanding(string(next.State)) {
			return []ledger.Effect{{Kind: botsvc.EffectAssistantWorkLanding, Subject: id}}, nil
		}
		return nil, nil
	})
	if err == nil && next.State == model.LandingLanded {
		b.IncorporateCarried(ctx, record)
	}
	return record, err
}

// landingKey is a landing's identity, for noticing that it moved.
func (b *Maintenance) prepareAbandonedLanding(ctx context.Context, r brokerstate.Record, prev *brokerstate.Landing, settled bool, next *brokerstate.Landing, head *brokerstate.BranchHead) (bool, error) {
	if r.Worktree != nil && !r.Worktree.Detached && b.tasks.Resources.Git != nil {
		*head = b.DeliveryHead(ctx, r.Worktree)
		if !head.Known {
			return false, model.Refuse(http.StatusServiceUnavailable, "branch_unreadable",
				"Git could not read the task's delivery branch to record the abandoned commit; retry when the repository is readable.")
		}
		next.DeliveryHead = head.Commit
	}
	if settled && next.SameAs(*prev) && prev.DeliveryHead == next.DeliveryHead {
		return true, nil
	}
	next.At = b.tasks.Now()
	return false, nil
}

func landingKey(l *brokerstate.Landing) string {
	if l == nil {
		return ""
	}
	return string(l.State) + "\x00" + l.Target + "\x00" + l.Commit + "\x00" + l.CarrierTask + "\x00" + l.Note
}

// ReadOnlyEvidence answers, for an isolated task that declared `"claims": []`
// and is ending by itself, whether it is one (readOnly) and what its own
// branch and checkout show it wrote — empty when they show nothing, a sentence
// when they show work or could not be read. A task that timed out or was
// cancelled is not asked: its tab may still be writing (settleEmpty).
func (b *Maintenance) ReadOnlyEvidence(ctx context.Context, id string, state model.State) (readOnly bool, wrote string) {
	if state != model.StateSuccess && state != model.StateFailure {
		return false, ""
	}
	r, _, err := b.tasks.Record(ctx, id)
	if err != nil || r.Worktree == nil || r.State.Terminal() {
		return false, ""
	}
	if declared, known := r.DeclaredWrites(); !known || len(declared) > 0 {
		return false, ""
	}
	return true, b.NothingToLandRefusal(ctx, r)
}

// NothingToLandRefusal is the sentence that says a task did write something.
// Empty means the claim is admitted.
func (b *Maintenance) NothingToLandRefusal(ctx context.Context, r brokerstate.Record) string {
	// A declared write set is a reservation, not a write: a shared task that
	// named src/ and committed nothing may say so. What refuses is evidence —
	// an isolated task's own branch and checkout, read below. The shared tree
	// holds everybody's work, so nothing in it is this task's to count.
	if r.Landing != nil && r.Landing.Target != "" {
		return "its landing obligation already names the target " + r.Landing.Target
	}
	if r.Worktree == nil {
		return ""
	}
	commits, commitsKnown := b.tasks.Resources.Git.Commits(ctx, r.Worktree.Repository, r.Worktree.Base, r.Worktree.Branch)
	var dirty, dirtyKnown bool
	kept := ""
	if resourcesvc.DirExists(r.Worktree.Path) {
		dirty, dirtyKnown = b.tasks.Resources.Git.Dirty(ctx, r.Worktree.Path)
	} else {
		// Taken by the sweep, which recorded what it held (reclaim.go).
		dirty, kept, dirtyKnown = b.ReclaimedDirty(ctx, r.ID)
		// Gone with no record of it, from a task whose tab never opened: no
		// assistant ever ran there, so the checkout held its base and nothing
		// else. Its branch is still asked, above.
		if !dirtyKnown && brokerstate.TabNeverOpened(r) {
			dirty, kept, dirtyKnown = false, "", true
		}
	}
	return DeliveryEvidence(commits, commitsKnown, dirty, dirtyKnown, kept)
}
