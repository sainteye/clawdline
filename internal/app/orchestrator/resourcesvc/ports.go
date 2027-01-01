package resourcesvc

import (
	"context"
	"io"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/project"
	"github.com/sainteye/clawdline/internal/domain/repository"
	"github.com/sainteye/clawdline/internal/domain/task"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// GitPort performs repository and worktree operations for the broker.
type GitPort interface {
	AddDetachedWorktree(ctx context.Context, repo, path, commit string) error
	AddWorktree(ctx context.Context, repo, path, branch, base string) error
	AdvanceBranch(ctx context.Context, repo, branch, from, to string) error
	ApplyToTree(ctx context.Context, repo, base string, patch []byte) (string, error)
	BinaryDiff(ctx context.Context, repo, from, to string) ([]byte, error)
	BranchExists(ctx context.Context, repo, branch string) (exists bool, known bool)
	BranchesContaining(ctx context.Context, repo, commit string) ([]string, error)
	CleanForClose(ctx context.Context, checkout string) (clean, known bool)
	CommonDir(ctx context.Context, dir string) (string, error)
	CommitMessage(ctx context.Context, repo, commit string) (string, error)
	CommitTree(ctx context.Context, repo, tree, parent, message string) (string, error)
	Commits(ctx context.Context, repo, base, branch string) (int, bool)
	CreateRef(ctx context.Context, repo, ref, commit string) error
	DeleteRefCAS(ctx context.Context, repo, ref, expectedCommit, targetRef, expectedTargetCommit string) error
	DeliveryPresence(ctx context.Context, repo, base, head, at string) (repository.Presence, error)
	Dirty(ctx context.Context, worktree string) (dirty bool, known bool)
	Filtered(ctx context.Context, checkout string) (bool, error)
	IsAncestor(ctx context.Context, repo, commit, branch string) (bool, error)
	Merged(ctx context.Context, repo, branch, target string) (merged bool, known bool)
	PatchesIn(ctx context.Context, repo, upstream, head, base string) (missing, total int, err error)
	PruneWorktrees(ctx context.Context, repo string) error
	ReadBranchPresence(ctx context.Context, repo string, branches []string) (map[string]bool, error)
	RefCommit(ctx context.Context, repo, ref string) (string, error)
	RemoveCleanWorktree(ctx context.Context, repo, path string) error
	RemoveWorktree(ctx context.Context, repo, path string) error
	ResolveCommit(ctx context.Context, repo, rev string) (string, error)
	SnapshotCheckout(ctx context.Context, checkout string) (repository.Snapshot, error)
	SnapshotWorkerCheckout(ctx context.Context, checkout string) (repository.Snapshot, string, error)
	Toplevel(ctx context.Context, dir string) (string, error)
	Tree(ctx context.Context, repo, commit string) (string, error)
	UpstreamEquivalents(ctx context.Context, repo, upstream, head, base string) ([]string, error)
	ValidBranchName(ctx context.Context, name string) bool
	WorktreeActivity(ctx context.Context, cwd string) (string, error)
	WorktreeCommitSince(ctx context.Context, dir string, since int64) (string, error)
	Worktrees(ctx context.Context, repo string) ([]repository.WorktreeEntry, error)
	NestedRepository(checkout string) (string, error)
}

// TaskDirPort publishes task briefings and reads their durable results.
type TaskDirPort interface {
	AdoptReady(id string, body []byte) error
	GateEvidenceUsage(id string) ([]string, int64, error)
	MatchesScheduledBrief(id string, brief map[string]any) bool
	Path(id string) string
	PurgeGateSubmissions(id string) error
	ReadAccepted(id string) (task.Progress, bool)
	ReadGateEvidence(id, artifactID string) (contract.WorkGateEvidenceReceipt, []byte, error)
	ReadGateResult(id string) (contract.WorkGateResultReceipt, []byte, error)
	ReadProgress(id string) (task.Progress, os.FileInfo, bool)
	ReadReady(id string) (task.Result, []byte, bool)
	ReadReport(id string, round int) (task.Result, []byte, error)
	ReadResult(id string) (task.Result, []byte, error)
	StoreGateEvidence(id, key string, meta contract.WorkGateEvidenceSubmission, src io.Reader, at time.Time) (contract.WorkGateEvidenceReceipt, error)
	StoreGateResult(id, key string, body []byte, verdict contract.WorkGateVerdict, at time.Time) (contract.WorkGateResultReceipt, error)
	Write(brief task.Brief, childMD string) (string, error)
	WriteCredential(id, secret string) error
	WriteInvestigationEvidence(id string, body []byte) (string, error)
	Directory() string
	ReadCredential(id, digest string) (string, error)
}

// ResourceFSPort opens managed resources and inspects legacy directories
// without adopting them.
type ResourceFSPort interface {
	OpenManaged(path string) (*taskresources.Service, error)
	InspectLegacyArtifacts(ctx context.Context, path string) (taskresource.Snapshot, error)
	InspectLegacyScratch(ctx context.Context, path string) (taskresource.Snapshot, error)
	LegacySize(ctx context.Context, path string) (int64, error)
	Manifest(ctx context.Context, path string) (taskresource.Snapshot, error)
	RemoveReviewedLegacyScratch(ctx context.Context, parentDir, name, expectedDigest string) error
	UsePresence(ctx context.Context, path string) string
}

func TaskRoot(tasks TaskDirPort) string {
	if tasks == nil {
		return ""
	}
	return tasks.Directory()
}

// ProjectsPort resolves filesystem-backed project identity and admits launches.
type ProjectsPort interface {
	Admit(project.LaunchRequest) (project.Launch, error)
	CanonicalProjectKey(dir string) (string, bool)
	ResolveScope(dir string) (project.Scope, bool)
}
