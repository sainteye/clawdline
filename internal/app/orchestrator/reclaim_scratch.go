package orchestrator

import (
	"context"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// reclaimTaskDir decides one task directory's `work/` — the scratch the
// briefing tells the child is deleted when the task ends — once the task is
// over and its owner provably gone. General and non-succeeded tasks keep the
// 24-hour recovery grace; succeeded read-only review/research/audit tasks with
// IsolationNone, no worktree, no callback, and explicitly empty declared writes
// use the shorter 2-hour window (resources.review_scratch_seconds).
//
// Only `work/`. The rest of the directory is the task's evidence: the brief,
// the result a completion notice tells the root to read, and `artifacts/`,
// which the briefing names as what the child wants kept. D25 puts the whole
// directory in the workspace class, but nothing here can preserve those files
// before removing them, and a root told to read a result.json that a sweep
// took is the Swift app's silent loss over again; so the directory stays, and
// whether it may go is left to a person (report.md).
func (b *Broker) reclaimTaskDir(ctx context.Context, rd reading, r Record, now time.Time, dryRun bool) ReclaimDecision {
	scratch := filepath.Join(r.Dir, "work")
	if !r.State.Terminal() {
		return kept(r, ReclaimTaskDir, scratch, WhyLive, nil)
	}
	if !dirExists(scratch) {
		return ReclaimDecision{}
	}
	if !ownedPath(taskRoot(b.Tasks), r.Dir, r.ID) || !ownedPath(r.Dir, scratch, "work") {
		return kept(r, ReclaimTaskDir, scratch, WhyPathNotOwned, map[string]any{"root": taskRoot(b.Tasks)})
	}
	if r.FinishedAt.IsZero() {
		return kept(r, ReclaimTaskDir, scratch, WhyEndUnknown, nil)
	}
	grace := b.reclaimGraceFor(r)
	if now.Sub(r.FinishedAt) < grace {
		return kept(r, ReclaimTaskDir, scratch, WhyGrace, map[string]any{"ended_at": r.FinishedAt.Unix(),
			"grace_seconds": int(grace.Seconds())})
	}
	checkout := ""
	if r.Worktree != nil {
		checkout = r.Worktree.Path
	}
	gone, why, owner := b.taskOwnerGone(ctx, rd, r, checkout)
	if !gone {
		return kept(r, ReclaimTaskDir, scratch, why, map[string]any{"owner": owner})
	}
	gateCacheRegistered := false
	if r.Gate != nil {
		registered, err := b.Store.GoCachesByOwner(ctx, "task", r.ID)
		if err != nil {
			return kept(r, ReclaimTaskDir, scratch, WhyUnreadable, map[string]any{"owner": owner})
		}
		if len(registered) > 0 {
			if len(registered) != 1 || registered[0].Path != b.gateScratch(r.ID).Cache || !registered[0].Rebuildable {
				return kept(r, ReclaimTaskDir, scratch, WhyUnrecorded, map[string]any{"owner": owner})
			}
			gateCacheRegistered = true
		}
	}
	preservation, err := b.taskPreservationDigest(ctx, r.ID)
	if err != nil {
		return kept(r, ReclaimTaskDir, scratch, WhyOutputsUnverified, map[string]any{"owner": owner})
	}
	snapshot, err := b.ResourceFS.InspectLegacyScratch(ctx, scratch)
	if err != nil {
		return kept(r, ReclaimTaskDir, scratch, WhyUnreadable, map[string]any{"owner": owner, "tree": "unverified"})
	}
	presence := b.resourceUsePresence(ctx, scratch)
	if presence != "absent" {
		why := WhyOwnerUnknown
		if presence == "present" {
			why = WhyOwnerPresent
		}
		return kept(r, ReclaimTaskDir, scratch, why, map[string]any{"open_files": presence})
	}
	bytes := snapshot.Logical
	if snapshot.AllocationKnown {
		bytes = snapshot.Allocated
	}
	d := ReclaimDecision{Task: r.ID, Subject: ReclaimTaskDir, Path: scratch, Reason: WhyWorkScratch, Bytes: bytes,
		Evidence: map[string]any{"owner": owner}}
	if dryRun {
		d.Outcome = ReclaimWouldRemove
		return d
	}
	intent := d
	intent.Outcome = reclaimRemoving
	if err := b.markReclaim(ctx, intent, b.now()); err != nil {
		d.Evidence["intent"] = err.Error()
		return kept(r, ReclaimTaskDir, scratch, WhyUnrecorded, d.Evidence)
	}
	if gateCacheRegistered {
		if err := b.Store.MarkGoCacheCleanup(ctx, b.gateScratch(r.ID).Cache, "task", r.ID,
			reclaimRemoving, WhyWorkScratch, b.now()); err != nil {
			d.Evidence["intent"] = err.Error()
			return kept(r, ReclaimTaskDir, scratch, WhyUnrecorded, d.Evidence)
		}
	}
	// Refresh all independent proofs after recording intent. Age and a
	// terminal state never replace preserved output or an idle filesystem.
	current, _, err := b.Record(ctx, r.ID)
	if err != nil || !current.State.Terminal() || !current.FinishedAt.Equal(r.FinishedAt) {
		return kept(r, ReclaimTaskDir, scratch, WhyChanged, d.Evidence)
	}
	gone, why, _ = b.taskOwnerGone(ctx, b.read(ctx), current, checkout)
	if !gone {
		return kept(r, ReclaimTaskDir, scratch, why, d.Evidence)
	}
	currentPreservation, e := b.taskPreservationDigest(ctx, r.ID)
	currentTree, te := b.ResourceFS.InspectLegacyScratch(ctx, scratch)
	if e != nil || te != nil || currentPreservation != preservation || currentTree.Digest != snapshot.Digest {
		return kept(r, ReclaimTaskDir, scratch, WhyChanged, d.Evidence)
	}
	if b.resourceUsePresence(ctx, scratch) != "absent" {
		return kept(r, ReclaimTaskDir, scratch, WhyOwnerUnknown, d.Evidence)
	}
	remove := b.removeTaskScratch
	if remove == nil {
		remove = func(root, path, name string) error { return removeOwned(b.ResourceFS, root, path, name) }
	}
	if err := remove(r.Dir, scratch, "work"); err != nil {
		d.Evidence["remove"] = err.Error()
		return kept(r, ReclaimTaskDir, scratch, WhyRemoveFailed, d.Evidence)
	}
	d.Outcome = ReclaimRemoved
	return d
}

// isShortScratchRetentionTask identifies completed read-only review/research/audit
// tasks with no worktree, no callback, IsolationNone, and explicitly empty
// declared writes so their throwaway work/ scratch can expire after 2 hours
// instead of waiting 24 hours while artifacts/ and result.json remain preserved.
func isShortScratchRetentionTask(r Record) bool {
	if r.State != StateSuccess || r.Worktree != nil || r.Isolation != IsolationNone || r.Callback != nil {
		return false
	}
	switch r.Kind {
	case "review", "research", "audit":
	default:
		return false
	}
	writes, known := r.DeclaredWrites()
	return known && len(writes) == 0
}

func (b *Broker) reclaimGraceFor(r Record) time.Duration {
	if b.ReclaimGrace != 0 {
		return b.reclaimGrace()
	}
	if isShortScratchRetentionTask(r) {
		return time.Duration(taskresource.ReviewScratchRetentionSecondsLimit) * time.Second
	}
	return ReclaimGraceDefault
}
