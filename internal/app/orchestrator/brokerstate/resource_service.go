package brokerstate

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/contract"
)

type ResourceService = resourcesvc.Service

type TaskDirPort = resourcesvc.TaskDirPort

type ProjectsPort = resourcesvc.ProjectsPort

type GitPort = resourcesvc.GitPort

type ResourceFSPort = resourcesvc.ResourceFSPort

type ReclaimDecision = resourcesvc.ReclaimDecision

type ReclaimReport = resourcesvc.ReclaimReport

type childGoCache = resourcesvc.ChildGoCache

type GateScratch = resourcesvc.GateScratch

const (
	ReclaimWorktree            = resourcesvc.ReclaimWorktree
	ReclaimTaskDir             = resourcesvc.ReclaimTaskDir
	ReclaimCallbackFiles       = resourcesvc.ReclaimCallbackFiles
	ReclaimRemoved             = resourcesvc.ReclaimRemoved
	ReclaimPreserved           = resourcesvc.ReclaimPreserved
	ReclaimKept                = resourcesvc.ReclaimKept
	ReclaimWouldRemove         = resourcesvc.ReclaimWouldRemove
	ReclaimWouldPreserve       = resourcesvc.ReclaimWouldPreserve
	WhyLanded                  = resourcesvc.WhyLanded
	WhyEmpty                   = resourcesvc.WhyEmpty
	WhyCommittedOnBranch       = resourcesvc.WhyCommittedOnBranch
	WhyPreserved               = resourcesvc.WhyPreserved
	WhyWorkScratch             = resourcesvc.WhyWorkScratch
	WhyCallbackFiles           = resourcesvc.WhyCallbackFiles
	WhyLive                    = resourcesvc.WhyLive
	WhyGrace                   = resourcesvc.WhyGrace
	WhyOwnerPresent            = resourcesvc.WhyOwnerPresent
	WhyOwnerUnknown            = resourcesvc.WhyOwnerUnknown
	WhyPathNotOwned            = resourcesvc.WhyPathNotOwned
	WhyUnreadable              = resourcesvc.WhyUnreadable
	WhyNested                  = resourcesvc.WhyNested
	WhyFiltered                = resourcesvc.WhyFiltered
	WhyPreserveFail            = resourcesvc.WhyPreserveFail
	WhyChanged                 = resourcesvc.WhyChanged
	WhyOutputsUnverified       = resourcesvc.WhyOutputsUnverified
	WhyUnrecorded              = resourcesvc.WhyUnrecorded
	WhyRemoveFailed            = resourcesvc.WhyRemoveFailed
	WhyReclaimDeadline         = resourcesvc.WhyReclaimDeadline
	ReclaimRemoving            = resourcesvc.ReclaimRemoving
	ReclaimGraceDefault        = resourcesvc.ReclaimGraceDefault
	ReclaimTaskArtifacts       = resourcesvc.ReclaimTaskArtifacts
	WhyArtifactRetention       = resourcesvc.WhyArtifactRetention
	WhyLandingUnsettled        = resourcesvc.WhyLandingUnsettled
	WhyPinned                  = resourcesvc.WhyPinned
	WhyEndUnknown              = resourcesvc.WhyEndUnknown
	ReclaimRootWorktree        = resourcesvc.ReclaimRootWorktree
	WhyRootWorktreeIdle        = resourcesvc.WhyRootWorktreeIdle
	ReclaimRootAssignmentCache = resourcesvc.ReclaimRootAssignmentCache
	WhyRootAssignmentCacheIdle = resourcesvc.WhyRootAssignmentCacheIdle

	// RootWorktreeRetentionSecondsLimit is the idle retention for landed Root checkouts.
	RootWorktreeRetentionSecondsLimit = 7 * 24 * 60 * 60
	// RootAssignmentCacheRetentionSecondsLimit is the idle retention for private Root Go caches.
	RootAssignmentCacheRetentionSecondsLimit = 7 * 24 * 60 * 60
	// StorageBreakdownCategorySecondsLimit bounds a single storage category measurement.
	StorageBreakdownCategorySecondsLimit = 5
)

func TaskRoot(tasks TaskDirPort) string { return resourcesvc.TaskRoot(tasks) }

func OwnedPath(root, path, name string) bool { return resourcesvc.OwnedPath(root, path, name) }

func RemoveOwned(fs ResourceFSPort, root, path, name string) error {
	return resourcesvc.RemoveOwned(fs, root, path, name)
}

func DirExists(path string) bool { return resourcesvc.DirExists(path) }

func RepoSlug(repo string) string { return resourcesvc.RepoSlug(repo) }

func BranchName(id string) string { return resourcesvc.BranchName(id) }

func ResourceOwnerScope() taskresources.Scope { return resourcesvc.ResourceOwnerScope() }

func StorageBreakdownCategoryCount() int { return resourcesvc.StorageBreakdownCategoryCount() }

func ScanStorageBreakdown(ctx context.Context, dir string, measure func(context.Context, string) (int64, error)) ([]contract.MachineStorageBucket, int64, bool) {
	return resourcesvc.ScanStorageBreakdown(ctx, dir, time.Duration(StorageBreakdownCategorySecondsLimit)*time.Second, measure)
}

func ScanStorageBreakdownWithCategoryTimeout(ctx context.Context, dir string, timeout time.Duration, measure func(context.Context, string) (int64, error)) ([]contract.MachineStorageBucket, int64, bool) {
	return resourcesvc.ScanStorageBreakdown(ctx, dir, timeout, measure)
}

// A handoff package under <state dir>/handoffs/<id> is kept while its
// handoff is under way and for HandoffPackageRetentionSecondsLimit after it
// ended, then removed (person's decision, 2026-11-27). It has ended when it
// failed to open (spawn_failed), or when it was delivered and nothing still
// waits on it: no Board or Session-board transfer pending, and a milestone
// handoff's receiver named. The clock is the record's last write, which is
// never earlier than the end. A package with no record, an unreadable record,
// a record naming another directory, a name that is not a handoff id, or a
// symbolic link is kept and counted as unknown: nothing proves it ended.
const (
	HandoffPackageRetentionSecondsLimit = 24 * 60 * 60
	// HandoffPackageSweepLimit is the most packages one sweep removes; the
	// rest wait for the next sweep, an hour later.
	HandoffPackageSweepLimit = 64
	HandoffPackageSweepEvery = time.Hour
	HandoffPackageSweepFirst = 5 * time.Minute
)

type HandoffSweepReport = resourcesvc.HandoffSweepReport

func ResourceTask(r Record) resourcesvc.Task {
	writes, known := r.DeclaredWrites()
	out := resourcesvc.Task{
		ID: r.ID, Repository: r.Repository, ProjectDir: r.ProjectDir, Dir: r.Dir,
		Kind: r.Kind, Assistant: r.Assistant, PermissionMode: r.PermissionMode,
		State: r.State, Callback: r.Callback, Result: r.Result, Verdict: r.Verdict,
		ReadOnly:        r.Isolation == IsolationNone && known && len(writes) == 0,
		ChildTerminalID: r.ChildTerminalID, ChildBackend: r.ChildBackend, SharedGoCache: r.SharedGoCache,
		SpawnedAt: r.SpawnedAt, FinishedAt: r.FinishedAt, HasReview: r.AssistantReview != nil,
	}
	if r.AssistantReview != nil {
		out.ReviewEndReason = r.AssistantReview.EndReason
	}
	if r.Gate != nil {
		out.Gate = resourceGateIdentity(r.Gate)
	}
	if r.Worktree != nil {
		out.Worktree = &resourcesvc.Checkout{Path: r.Worktree.Path}
	}
	if r.Landing != nil {
		out.Landing = &resourcesvc.LandingEvidence{State: r.Landing.State, At: r.Landing.At}
	}
	return out
}

func resourceGateIdentity(g *GateOrigin) *resourcesvc.GateIdentity {
	if g == nil {
		return nil
	}
	return &resourcesvc.GateIdentity{
		RoundID: g.RoundID, CandidateCommit: g.Candidate.Commit, CandidateTree: g.Candidate.Tree,
		CriteriaVersion: g.Acceptance.Version, CriteriaDigest: g.Acceptance.Digest,
	}
}

func ReclaimTabsOrEmpty(tabs resourcesvc.TabEvidence) resourcesvc.TabEvidence {
	if tabs == nil {
		return ResourceTabs(Reading{})
	}
	return tabs
}

func ResourceTabs(rd Reading) resourcesvc.TabEvidence {
	return func(task resourcesvc.Task) (string, string, map[string]any) {
		r := Record{ChildTerminalID: task.ChildTerminalID, ChildBackend: task.ChildBackend, State: task.State, SpawnedAt: task.SpawnedAt}
		answer, why := OwnerTabEvidence(rd, r)
		evidence := map[string]any{"terminal": r.ChildTerminalID, "backend": r.ChildBackend,
			"reading_sessions": len(rd.Sessions), "source_complete": rd.SourceComplete(r.ChildBackend)}
		return answer, why, evidence
	}
}

func CallbackResourceFailure(ctx context.Context, id string, err error) string {
	return resourcesvc.CallbackResourceFailure(ctx, id, err)
}

func (b *TaskLedger) WorktreeRoot() string { return resourcesvc.WorktreeRoot(b.Dir) }

func (b *TaskLedger) WorktreePath(repo, id string) string {
	return resourcesvc.WorktreePath(b.Dir, repo, id)
}

func (b *TaskLedger) ReclaimGrace() time.Duration { return b.Resources.Grace() }

func (b *TaskLedger) ReclaimGraceFor(r Record) time.Duration {
	return b.Resources.GraceFor(ResourceTask(r))
}

func ArtifactRetention() time.Duration { return resourcesvc.ArtifactRetention() }

func ArtifactRetentionState(state State) bool { return resourcesvc.ArtifactRetentionState(state) }

func ValidateGateGoCache(taskDir, path string) error {
	return resourcesvc.ValidateGateGoCache(taskDir, path)
}

func (b *TaskLedger) GateScratch(taskID string) GateScratch { return b.Resources.GateScratch(taskID) }
