package beatsvc

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/repository"
)

// MergedBranchRetentionSecondsLimit is how long a landed clawdline/task/<uuid>
// branch stays before CAS-verified deletion removes the ref: 7 days.
const MergedBranchRetentionSecondsLimit = 7 * 24 * 60 * 60

const (
	ReclaimTaskBranch    = "branch"
	WhyMergedBranch      = "merged_branch"
	WhyBranchNotAncestor = "branch_not_ancestor"
	WhyBranchCheckedOut  = "branch_checked_out"
	WhyBranchChanged     = "branch_changed"
)

// ReclaimMergedBranches safely deletes refs/heads/clawdline/task/<uuid> branches
// whose broker landing state is strictly LandingLanded past 7 days, whose exact
// SHA is still an ancestor of the recorded target ref, and that are not checked
// out in any worktree. All non-task branches, squash/incorporated landings, and
// branches with new commits are preserved untouched.
func (b *Maintenance) ReclaimMergedBranches(ctx context.Context, records []brokerstate.Record, rep *resourcesvc.ReclaimReport, dryRun bool) {
	if b.tasks.Resources.Git == nil {
		return
	}
	retention := time.Duration(MergedBranchRetentionSecondsLimit) * time.Second
	for i := range records {
		if ctx.Err() != nil {
			return
		}
		r := records[i]
		if !r.State.Terminal() || r.Worktree == nil || r.Worktree.Repository == "" {
			continue
		}
		expectedBranch := "clawdline/task/" + r.ID
		if r.Worktree.Branch != expectedBranch {
			continue
		}
		if r.Landing == nil || r.Landing.State != model.LandingLanded || r.Landing.Target == "" {
			continue
		}
		landedAt := r.Landing.At
		if landedAt.IsZero() {
			landedAt = r.FinishedAt
		}
		if landedAt.IsZero() || rep.At.Sub(landedAt) < retention {
			continue
		}
		repo := r.Worktree.Repository
		ref := "refs/heads/" + expectedBranch
		expectedSHA, err := b.tasks.Resources.Git.RefCommit(ctx, repo, ref)
		if err != nil || len(expectedSHA) != 40 {
			continue
		}
		targetRef := qualifyBranchRef(r.Landing.Target)
		targetSHA, err := b.tasks.Resources.Git.RefCommit(ctx, repo, targetRef)
		if err != nil || len(targetSHA) != 40 {
			continue
		}
		isAnc, err := b.tasks.Resources.Git.IsAncestor(ctx, repo, expectedSHA, targetSHA)
		if err != nil {
			continue
		}
		if !isAnc {
			b.decide(ctx, rep, brokerstate.Kept(r, ReclaimTaskBranch, ref, WhyBranchNotAncestor, map[string]any{
				"sha": expectedSHA, "target": targetRef, "target_sha": targetSHA,
			}), dryRun)
			continue
		}
		wts, err := b.tasks.Resources.Git.Worktrees(ctx, repo)
		if err != nil {
			continue
		}
		if branchCheckedOut(wts, ref) {
			b.decide(ctx, rep, brokerstate.Kept(r, ReclaimTaskBranch, ref, WhyBranchCheckedOut, map[string]any{
				"sha": expectedSHA,
			}), dryRun)
			continue
		}
		d := resourcesvc.ReclaimDecision{
			Task:     r.ID,
			Subject:  ReclaimTaskBranch,
			Path:     ref,
			Reason:   WhyMergedBranch,
			Evidence: map[string]any{"sha": expectedSHA, "target": r.Landing.Target, "repo": filepath.Clean(repo)},
		}
		if dryRun {
			d.Outcome = resourcesvc.ReclaimWouldRemove
			b.decide(ctx, rep, d, true)
			continue
		}
		intent := d
		intent.Outcome = resourcesvc.ReclaimRemoving
		if err := b.MarkReclaim(ctx, intent, b.tasks.Now()); err != nil {
			b.decide(ctx, rep, brokerstate.Kept(r, ReclaimTaskBranch, ref, resourcesvc.WhyUnrecorded, map[string]any{"intent": err.Error()}), false)
			continue
		}
		wts2, err := b.tasks.Resources.Git.Worktrees(ctx, repo)
		if err != nil || branchCheckedOut(wts2, ref) {
			b.decide(ctx, rep, brokerstate.Kept(r, ReclaimTaskBranch, ref, WhyBranchCheckedOut, map[string]any{"sha": expectedSHA}), false)
			continue
		}
		if err := b.tasks.Resources.Git.DeleteRefCAS(ctx, repo, ref, expectedSHA, targetRef, targetSHA); err != nil {
			b.decide(ctx, rep, brokerstate.Kept(r, ReclaimTaskBranch, ref, WhyBranchChanged, map[string]any{
				"sha": expectedSHA, "target": targetRef, "target_sha": targetSHA, "error": err.Error(),
			}), false)
			continue
		}
		d.Outcome = resourcesvc.ReclaimRemoved
		b.decide(ctx, rep, d, false)
	}
}

func qualifyBranchRef(target string) string {
	if strings.HasPrefix(target, "refs/") {
		return target
	}
	return "refs/heads/" + target
}

func branchCheckedOut(wts []repository.WorktreeEntry, ref string) bool {
	for _, wt := range wts {
		if wt.Branch == ref {
			return true
		}
	}
	return false
}

// ReclaimedDirty is what the sweep recorded about a checkout it took: whether
// the checkout held anything beyond its commit, and where that was kept. The
// second answer is false when the sweep has no record of taking it — a
// checkout gone some other way is unknown, as it always was.
func (b *Maintenance) ReclaimedDirty(ctx context.Context, taskID string) (dirty bool, kept string, known bool) {
	row, err := b.tasks.Store.Handovers.ReclaimOf(ctx, taskID, resourcesvc.ReclaimWorktree)
	if err != nil {
		return false, "", false
	}
	switch row.Outcome {
	case resourcesvc.ReclaimPreserved:
		return true, PreservationBranch(taskID), true
	case resourcesvc.ReclaimRemoved:
		return false, "", true
	}
	return false, "", false
}
