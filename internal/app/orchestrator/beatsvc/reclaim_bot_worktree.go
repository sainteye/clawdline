package beatsvc

import (
	"context"
	"log"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/repository"
)

func (b *Maintenance) botWorktreeReclaimReason(ctx context.Context, r brokerstate.Record, snap repository.Snapshot, onBranch bool, evidence map[string]any) (string, bool) {
	if snap.Dirty() || !onBranch || r.Landing == nil {
		return "", false
	}
	if code := b.runtime.ProveWorkAutoCloseChild(ctx, r); code != "" {
		evidence["close_proof"] = code
		return "", false
	}
	switch r.Landing.State {
	case model.LandingLanded:
		if r.Landing.Target != "main" || r.Landing.DeliveryHead != snap.Head || !b.landedOnTarget(ctx, r, snap.Head, evidence) {
			return "", false
		}
		return resourcesvc.WhyLanded, true
	case model.LandingNothingToLand:
		return resourcesvc.WhyEmpty, true
	case model.LandingAbandoned:
		if r.State != model.StateFailure {
			return "", false
		}
		return "abandoned", true
	default:
		return "", false
	}
}

// RemoveBotWorktreeNow runs the same ownership, open-file, snapshot, intent
// receipt, and non-force removal safeguards as reclaimCheckout immediately
// after the dispatcher closes a settled Bot child Session. The delivery branch
// is preserved under existing branch rules.
func (b *Maintenance) RemoveBotWorktreeNow(ctx context.Context, r brokerstate.Record) resourcesvc.ReclaimDecision {
	if !r.BotWorker() || !r.State.Terminal() || r.Worktree == nil || b.tasks.Resources.Git == nil {
		return resourcesvc.ReclaimDecision{}
	}
	w := r.Worktree
	path := w.Path
	if path == "" || w.Repository == "" || !resourcesvc.DirExists(path) {
		return resourcesvc.ReclaimDecision{}
	}
	rmCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeTimeout)
	defer cancel()
	record := func(d resourcesvc.ReclaimDecision) resourcesvc.ReclaimDecision {
		if d.Subject != "" {
			if err := b.MarkReclaim(rmCtx, d, b.tasks.Now()); err != nil {
				log.Printf("orchestrator: close worktree decision for %s (%s) could not be recorded: %v", d.Task, d.Outcome, err)
			}
		}
		return d
	}
	if !resourcesvc.OwnedPath(b.tasks.WorktreeRoot(), path, r.ID) {
		return record(brokerstate.Kept(r, resourcesvc.ReclaimWorktree, path, resourcesvc.WhyPathNotOwned, map[string]any{"root": b.tasks.WorktreeRoot()}))
	}
	if inside, err := b.Occupied(rmCtx, path); err != nil || inside != "" {
		if err != nil {
			return record(brokerstate.Kept(r, resourcesvc.ReclaimWorktree, path, resourcesvc.ProcessTableReclaimReason(err), map[string]any{"process_table": err.Error()}))
		}
		return record(brokerstate.Kept(r, resourcesvc.ReclaimWorktree, path, resourcesvc.WhyOwnerPresent, map[string]any{"process_table": inside}))
	}
	if presence, why := b.worktreeUse(rmCtx, path); why != "" {
		return record(brokerstate.Kept(r, resourcesvc.ReclaimWorktree, path, why, map[string]any{"open_files": presence}))
	}
	entry, err := b.listedCheckout(rmCtx, w.Repository, path)
	if err != nil {
		return record(brokerstate.Kept(r, resourcesvc.ReclaimWorktree, path, resourcesvc.WhyUnreadable, map[string]any{"worktree_list": err.Error()}))
	}
	if entry == nil || entry.Locked {
		return record(brokerstate.Kept(r, resourcesvc.ReclaimWorktree, path, resourcesvc.WhyPathNotOwned,
			map[string]any{"listed_by_repository": entry != nil, "locked": entry != nil && entry.Locked}))
	}
	if nested, err := b.tasks.Resources.Git.NestedRepository(path); err != nil || nested != "" {
		if err != nil {
			return record(brokerstate.Kept(r, resourcesvc.ReclaimWorktree, path, resourcesvc.WhyUnreadable, map[string]any{"walk": err.Error()}))
		}
		return record(brokerstate.Kept(r, resourcesvc.ReclaimWorktree, path, resourcesvc.WhyNested, map[string]any{"nested": nested}))
	}
	if filtered, err := b.tasks.Resources.Git.Filtered(rmCtx, path); err != nil || filtered {
		if err != nil {
			return record(brokerstate.Kept(r, resourcesvc.ReclaimWorktree, path, resourcesvc.WhyUnreadable, map[string]any{"attributes": err.Error()}))
		}
		return record(brokerstate.Kept(r, resourcesvc.ReclaimWorktree, path, resourcesvc.WhyFiltered, nil))
	}
	snap, err := b.tasks.Resources.Git.SnapshotCheckout(rmCtx, path)
	if err != nil {
		return record(brokerstate.Kept(r, resourcesvc.ReclaimWorktree, path, resourcesvc.WhyUnreadable, map[string]any{"snapshot": err.Error()}))
	}
	evidence := map[string]any{
		"repository": w.Repository, "branch": w.Branch, "base": w.Base,
		"head": snap.Head, "head_tree": snap.HeadTree, "tree": snap.Tree, "dirty": snap.Dirty(),
		"listed_branch": entry.Branch, "detached": entry.Detached,
	}
	onBranch := w.Detached
	if !w.Detached {
		tip, tipErr := b.tasks.Resources.Git.RefCommit(rmCtx, w.Repository, "refs/heads/"+w.Branch)
		if tipErr == nil {
			evidence["branch_tip"] = tip
			onBranch = tip == snap.Head
		}
	}
	reason, ok := b.botWorktreeReclaimReason(rmCtx, r, snap, onBranch, evidence)
	if !ok {
		return record(brokerstate.Kept(r, resourcesvc.ReclaimWorktree, path, "bot_worktree_not_landed_clean", evidence))
	}
	bytes, _ := dirBytes(path)
	decision := resourcesvc.ReclaimDecision{
		Task: r.ID, Subject: resourcesvc.ReclaimWorktree, Path: path, Bytes: bytes,
		Evidence: evidence, Reason: reason,
	}
	return record(b.RemoveCheckout(rmCtx, r, snap, decision))
}
