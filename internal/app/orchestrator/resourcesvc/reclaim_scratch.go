package resourcesvc

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// ReclaimScratch decides one task directory's `work/` — the scratch the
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
func (s *Service) ReclaimScratch(ctx context.Context, tabs TabEvidence, r Task, now time.Time, dryRun bool) (decision ReclaimDecision) {
	scratch := filepath.Join(r.Dir, "work")
	if !r.State.Terminal() {
		return kept(r, ReclaimTaskDir, scratch, WhyLive, nil)
	}
	if !DirExists(scratch) {
		return ReclaimDecision{}
	}
	if !OwnedPath(TaskRoot(s.Tasks), r.Dir, r.ID) || !OwnedPath(r.Dir, scratch, "work") {
		return kept(r, ReclaimTaskDir, scratch, WhyPathNotOwned, map[string]any{"root": TaskRoot(s.Tasks)})
	}
	defer func() {
		if decision.Outcome == ReclaimKept {
			if bytes, err := s.FS.LegacySize(ctx, scratch); err == nil {
				decision.Bytes = bytes
			}
		}
	}()
	if r.FinishedAt.IsZero() {
		return kept(r, ReclaimTaskDir, scratch, WhyEndUnknown, nil)
	}
	grace := s.GraceFor(r)
	if now.Sub(r.FinishedAt) < grace {
		return kept(r, ReclaimTaskDir, scratch, WhyGrace, map[string]any{"ended_at": r.FinishedAt.Unix(),
			"grace_seconds": int(grace.Seconds())})
	}
	checkout := ""
	if r.Worktree != nil {
		checkout = r.Worktree.Path
	}
	gone, why, owner := s.taskOwnerGone(ctx, tabs, r, checkout)
	if !gone {
		return kept(r, ReclaimTaskDir, scratch, why, map[string]any{"owner": owner})
	}
	gateCacheRegistered := false
	if r.Gate != nil {
		registered, err := s.store().Resources.GoCachesByOwner(ctx, "task", r.ID)
		if err != nil {
			return kept(r, ReclaimTaskDir, scratch, WhyUnreadable, map[string]any{"owner": owner})
		}
		if len(registered) > 0 {
			if len(registered) != 1 || registered[0].Path != s.GateScratch(r.ID).Cache || !registered[0].Rebuildable {
				return kept(r, ReclaimTaskDir, scratch, WhyUnrecorded, map[string]any{"owner": owner})
			}
			gateCacheRegistered = true
		}
	}
	preservation, err := s.PreservationDigest(ctx, r.ID)
	if err != nil {
		return kept(r, ReclaimTaskDir, scratch, WhyOutputsUnverified, map[string]any{"owner": owner})
	}
	snapshot, err := s.FS.InspectLegacyScratch(ctx, scratch)
	if err != nil {
		evidence := map[string]any{"owner": owner, "tree": err.Error()}
		var boundary *taskresource.ScratchBoundaryError
		if errors.As(err, &boundary) {
			evidence["path"] = boundary.Path
			return kept(r, ReclaimTaskDir, scratch, boundary.Rule, evidence)
		}
		return kept(r, ReclaimTaskDir, scratch, WhyUnreadable, evidence)
	}
	presence := s.UsePresence(ctx, scratch)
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
	intent.Outcome = ReclaimRemoving
	if err := MarkReclaim(ctx, s.store().Handovers, intent, s.timing.Now()); err != nil {
		d.Evidence["intent"] = err.Error()
		return kept(r, ReclaimTaskDir, scratch, WhyUnrecorded, d.Evidence)
	}
	if gateCacheRegistered {
		if err := s.store().Resources.MarkGoCacheCleanup(ctx, s.GateScratch(r.ID).Cache, "task", r.ID,
			ReclaimRemoving, WhyWorkScratch, s.timing.Now()); err != nil {
			d.Evidence["intent"] = err.Error()
			return kept(r, ReclaimTaskDir, scratch, WhyUnrecorded, d.Evidence)
		}
	}
	// Refresh all independent proofs after recording intent. Age and a
	// terminal state never replace preserved output or an idle filesystem.
	current, err := s.source.ReadTask(ctx, r.ID)
	if err != nil || !current.State.Terminal() || !current.FinishedAt.Equal(r.FinishedAt) {
		return kept(r, ReclaimTaskDir, scratch, WhyChanged, d.Evidence)
	}
	gone, why, _ = s.taskOwnerGone(ctx, s.ownership.ChildTabs(ctx), current, checkout)
	if !gone {
		return kept(r, ReclaimTaskDir, scratch, why, d.Evidence)
	}
	currentPreservation, e := s.PreservationDigest(ctx, r.ID)
	if e != nil || currentPreservation != preservation {
		return kept(r, ReclaimTaskDir, scratch, WhyChanged, d.Evidence)
	}
	if s.UsePresence(ctx, scratch) != "absent" {
		return kept(r, ReclaimTaskDir, scratch, WhyOwnerUnknown, d.Evidence)
	}
	if err := RemoveOwned(ctx, s.FS, r.Dir, scratch, "work", snapshot.Digest); err != nil {
		d.Evidence["remove"] = err.Error()
		if errors.Is(err, taskresource.ErrScratchChanged) {
			return kept(r, ReclaimTaskDir, scratch, WhyChanged, d.Evidence)
		}
		return kept(r, ReclaimTaskDir, scratch, WhyRemoveFailed, d.Evidence)
	}
	d.Outcome = ReclaimRemoved
	return d
}

// isShortScratchRetentionTask identifies completed read-only review/research/audit
// tasks with no worktree, no callback, IsolationNone, and explicitly empty
// declared writes so their throwaway work/ scratch can expire after 2 hours
// instead of waiting 24 hours while artifacts/ and result.json remain preserved.
func isShortScratchRetentionTask(r Task) bool {
	if r.State != model.StateSuccess || r.Worktree != nil || !r.ReadOnly || r.Callback != nil {
		return false
	}
	switch r.Kind {
	case "review", "research", "audit":
	default:
		return false
	}
	return true
}

func (s *Service) GraceFor(r Task) time.Duration {
	if s.ReclaimGrace != 0 {
		return s.Grace()
	}
	if isShortScratchRetentionTask(r) {
		return time.Duration(taskresource.ReviewScratchRetentionSecondsLimit) * time.Second
	}
	return ReclaimGraceDefault
}
