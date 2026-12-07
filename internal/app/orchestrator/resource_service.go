package orchestrator

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"runtime"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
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
	reclaimRemoving            = resourcesvc.ReclaimRemoving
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

func taskRoot(tasks TaskDirPort) string      { return resourcesvc.TaskRoot(tasks) }
func ownedPath(root, path, name string) bool { return resourcesvc.OwnedPath(root, path, name) }
func removeOwned(fs ResourceFSPort, root, path, name string) error {
	return resourcesvc.RemoveOwned(fs, root, path, name)
}
func dirExists(path string) bool              { return resourcesvc.DirExists(path) }
func RepoSlug(repo string) string             { return resourcesvc.RepoSlug(repo) }
func BranchName(id string) string             { return resourcesvc.BranchName(id) }
func ResourceOwnerScope() taskresources.Scope { return resourcesvc.ResourceOwnerScope() }
func StorageBreakdownCategoryCount() int      { return resourcesvc.StorageBreakdownCategoryCount() }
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
	handoffPackageSweepEvery = time.Hour
	handoffPackageSweepFirst = 5 * time.Minute
)

// handoffEnded says whether nothing still waits on this handoff's package.
func handoffEnded(h Handoff) bool {
	switch h.State {
	case HandoffSpawnFailed:
		return true
	case HandoffDelivered:
		boards := h.SessionBoards != nil && len(h.SessionBoards.Boards) > 0
		if (len(h.BoardItems) > 0 || boards) && h.BoardTransferredAt == 0 {
			return false
		}
		if h.Milestone && h.Receiver == "" {
			return false
		}
		return true
	}
	return false
}

type HandoffSweepReport = resourcesvc.HandoffSweepReport

func (b *Broker) sweepHandoffPackagesDue(ctx context.Context) {
	if !b.Resources.HandoffSweep.BeginIfDue(b.now(), handoffPackageSweepFirst, handoffPackageSweepEvery) {
		return
	}
	go func() {
		defer b.Resources.HandoffSweep.Finish()
		sweep, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		_, _ = b.SweepHandoffPackages(sweep)
	}()
}

func (b *Broker) SweepHandoffPackages(ctx context.Context) (HandoffSweepReport, error) {
	return resourcesvc.SweepHandoffPackages(ctx, b.HandoffRoot(), b.now,
		HandoffPackageRetentionSecondsLimit*time.Second, HandoffPackageSweepLimit, handoffPackageSource{b})
}

type handoffPackageSource struct{ b *Broker }

func (p handoffPackageSource) ValidID(id string) bool { return uuidShape.MatchString(id) }

func (p handoffPackageSource) ReadPackage(ctx context.Context, id string) (resourcesvc.HandoffPackage, error) {
	row, err := p.b.Store.ReadOpened(ctx, ledger.TableHandoffs, id)
	if err != nil {
		return resourcesvc.HandoffPackage{}, err
	}
	h, err := decodeHandoff(row)
	if err != nil {
		return resourcesvc.HandoffPackage{}, err
	}
	return resourcesvc.HandoffPackage{ID: h.ID, Dir: h.Dir, UpdatedAt: row.UpdatedAt, Ended: handoffEnded(h)}, nil
}

func (p handoffPackageSource) RecordRemoval(ctx context.Context, id string, at int64) error {
	_, err := p.b.updateHandoff(ctx, id, "handoff.package_removed", func(x *Handoff) { x.PackageRemovedAt = at })
	return err
}

func (p resourceOwnerEvidence) CallbackPresence(r resourcesvc.Task) string {
	if r.Callback == nil {
		return "unknown"
	}
	if r.Callback.PGID <= 0 {
		if r.State.Terminal() && r.Callback.NotStarted {
			return "absent"
		}
		return "unknown"
	}

	path := (callbackFiles{r.Dir}).lock()
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "unknown"
	}
	held, err := lockHeld(path)
	if err != nil {
		return "unknown"
	}
	if held {
		return "present"
	}
	pgid := r.Callback.PGID
	presence := callbackGroupPresence(pgid)
	// XNU will only reissue a PID after releasing that number from its
	// process-group table. Read the new leader's identity after the lock is
	// free so a reused numeric PGID cannot keep a completed callback alive.
	if runtime.GOOS == "darwin" && presence != "absent" && r.State.Terminal() &&
		r.Callback.PID == pgid && r.Callback.LeaderStart != 0 && sameGroup(pgid, pgid) &&
		p.b.leaderStart(pgid) > r.Callback.LeaderStart {
		return "absent"
	}
	return presence
}

func (b *Broker) resourceService() *resourcesvc.Service {
	b.Resources.Bind(b.Store, resourceTaskSource{b}, resourceOwnerEvidence{b}, resourcesvc.Timing{
		Now: b.now, Record: recordContext, SweepTimeout: reclaimDeadline,
		LeaseKind: ResourceCompile, LeaseKey: compileKey, LeasePoll: leaseRetry * time.Second, WaiterTTL: waiterSilence,
	}, resourcesvc.AdmissionRecovery{
		ProcessTableStalled: func() bool {
			_, stalled := ProcessTableReadStatus()
			return stalled
		},
		Reclaim: func(ctx context.Context) error {
			_, err := b.Reclaim(ctx, false)
			return err
		},
	})
	return &b.Resources
}

type resourceTaskSource struct{ b *Broker }

func (p resourceTaskSource) ReadTask(ctx context.Context, id string) (resourcesvc.Task, error) {
	r, _, err := p.b.Record(ctx, id)
	return resourceTask(r), err
}

func (p resourceTaskSource) DecodeTask(raw json.RawMessage) (resourcesvc.Task, error) {
	r, err := Decode(raw)
	if err != nil {
		return resourcesvc.Task{}, err
	}
	if !IsTaskID(r.ID) {
		return resourcesvc.Task{}, model.NotFoundTask()
	}
	return resourceTask(r), nil
}

func (p resourceTaskSource) ReadRoot(ctx context.Context, id string) (RootAssignment, error) {
	return p.b.RootAssignmentByID(ctx, id)
}

func (p resourceTaskSource) RootDirectory() string { return p.b.AssignmentRoot() }

func (p resourceTaskSource) GateArtifactsVerified(id string, result contract.WorkGateResult) bool {
	return p.b.validateGateArtifacts(id, result) == nil
}

func resourceTask(r Record) resourcesvc.Task {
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

func resourceMutator(b *Broker, result *Record) resourcesvc.MutateTask {
	return func(ctx context.Context, id, event string, change func(*resourcesvc.Task) error) (resourcesvc.Task, error) {
		next, err := b.mutate(ctx, id, event, func(r *Record) error {
			t := resourceTask(*r)
			if err := change(&t); err != nil {
				return err
			}
			r.Callback, r.SharedGoCache = t.Callback, t.SharedGoCache
			return nil
		})
		*result = next
		return resourceTask(next), err
	}
}

type resourceOwnerEvidence struct{ b *Broker }

func (p resourceOwnerEvidence) ChildTabs(ctx context.Context) resourcesvc.TabEvidence {
	return resourceTabs(p.b.read(ctx))
}

func reclaimTabsOrEmpty(tabs resourcesvc.TabEvidence) resourcesvc.TabEvidence {
	if tabs == nil {
		return resourceTabs(reading{})
	}
	return tabs
}

func resourceTabs(rd reading) resourcesvc.TabEvidence {
	return func(task resourcesvc.Task) (string, string, map[string]any) {
		r := Record{ChildTerminalID: task.ChildTerminalID, ChildBackend: task.ChildBackend, State: task.State, SpawnedAt: task.SpawnedAt}
		answer, why := ownerTabEvidence(rd, r)
		evidence := map[string]any{"terminal": r.ChildTerminalID, "backend": r.ChildBackend,
			"reading_sessions": len(rd.sessions), "source_complete": rd.sourceComplete(r.ChildBackend)}
		return answer, why, evidence
	}
}

func (p resourceOwnerEvidence) RootPresence(ctx context.Context, a RootAssignment) (bool, string, error) {
	var processErr error
	proof := rootCleanupWithOccupancy(p.b.read(ctx), a, func(paths ...string) (string, error) {
		inside, err := p.b.occupied(ctx, paths...)
		processErr = err
		return inside, err
	})
	return proof.Completion, proof.Owner, processErr
}

func (p resourceOwnerEvidence) Occupied(ctx context.Context, paths ...string) (string, error) {
	return p.b.occupied(ctx, paths...)
}

func (p resourceOwnerEvidence) OccupancySnapshot(ctx context.Context) func(...string) (string, error) {
	return p.b.occupancySnapshot(ctx)
}

func (p resourceOwnerEvidence) Uses(ctx context.Context, path string) (string, bool) {
	if p.b.Processes != nil && p.b.Processes.SupportsUses() {
		return p.b.Processes.Uses(ctx, path), true
	}
	return "", false
}

func (b *Broker) EnableTaskResources() error { return b.resourceService().Enable(b.Dir) }
func (b *Broker) StopResourceWorkers(ctx context.Context) error {
	return b.Resources.StopWorkers(ctx)
}
func (b *Broker) CloseTaskResources() error { return b.resourceService().Close() }
func (b *Broker) AdmitHeavyResources(ctx context.Context) error {
	return b.resourceService().AdmitHeavy(ctx)
}
func (b *Broker) SweepTaskResources(ctx context.Context, after string) (taskresources.Result, string, error) {
	return b.resourceService().Sweep(ctx, after)
}
func (b *Broker) ArtifactsExpired(ctx context.Context, id string) (ledger.Reclaim, bool) {
	return b.resourceService().ArtifactsExpired(ctx, id)
}
func (b *Broker) UseCallbackGoCache(ctx context.Context, id string) (taskresources.Allocation, error) {
	var updated Record
	return b.resourceService().UseCallbackGoCache(ctx, id, resourceMutator(b, &updated))
}
func (b *Broker) prepareCallbackResources(ctx context.Context, r Record) (Record, error) {
	updated := r
	next, err := b.resourceService().PrepareCallback(ctx, resourceTask(r), resourceMutator(b, &updated))
	if next.ID == "" {
		return Record{}, err
	}
	return updated, err
}
func callbackResourceFailure(ctx context.Context, id string, err error) string {
	return resourcesvc.CallbackResourceFailure(ctx, id, err)
}
func (b *Broker) callbackResourceMetadataNeeded(ctx context.Context, id string) bool {
	return b.resourceService().CallbackMetadataNeeded(ctx, id)
}
func (b *Broker) callbackResourcePresence(r Record) string {
	return (resourceOwnerEvidence{b}).CallbackPresence(resourceTask(r))
}
func (b *Broker) resourceUsePresence(ctx context.Context, path string) string {
	return b.resourceService().UsePresence(ctx, path)
}
func (b *Broker) resourceOwner(ctx context.Context, kind, id string) (taskresources.OwnerState, error) {
	return b.resourceService().Owner(ctx, kind, id)
}
func (b *Broker) requestManagedResourceCleanup(ctx context.Context) {
	b.resourceService().ScheduleCleanup(ctx, false)
}
func (b *Broker) spawnWithGoCache(ctx context.Context, r Record, cwd, secret string, opened func()) Record {
	updated := r
	_, err := b.resourceService().PrepareChildGoCache(ctx, resourceTask(r), cwd, resourceMutator(b, &updated), func() bool {
		return len(codexGitWritePaths(r, cwd)) > 0
	})
	if err == nil {
		r = updated
	} else {
		log.Printf("broker: task %s could not attach its Project Go cache: %v", r.ID, err)
	}
	return b.spawn(ctx, r, cwd, secret, opened)
}
func (b *Broker) registerGateGoCache(ctx context.Context, r Record) error {
	return b.resourceService().RegisterGateGoCache(ctx, resourceTask(r))
}
func (b *Broker) recordTaskGoCacheDecision(ctx context.Context, r Record, d ReclaimDecision, at time.Time) {
	b.resourceService().RecordGoCacheDecision(ctx, resourceTask(r), d, at)
}
func (b *Broker) WorktreeRoot() string { return resourcesvc.WorktreeRoot(b.Dir) }
func (b *Broker) worktreePath(repo, id string) string {
	return resourcesvc.WorktreePath(b.Dir, repo, id)
}
func (b *Broker) reclaimTaskDir(ctx context.Context, rd reading, r Record, now time.Time, dryRun bool) ReclaimDecision {
	return b.resourceService().ReclaimScratch(ctx, resourceTabs(rd), resourceTask(r), now, dryRun)
}
func (b *Broker) reclaimTaskArtifacts(ctx context.Context, rd reading, r Record, now time.Time, dryRun bool) ReclaimDecision {
	return b.resourceService().ReclaimArtifacts(ctx, resourceTabs(rd), resourceTask(r), now, dryRun)
}
func (b *Broker) reclaimRootWorktrees(ctx context.Context, rep *ReclaimReport, dryRun bool) {
	b.resourceService().ReclaimRootWorktrees(ctx, rep, RootWorktreeRetentionSecondsLimit*time.Second, dryRun)
}
func (b *Broker) reclaimRootAssignmentCaches(ctx context.Context, rep *ReclaimReport, dryRun bool) {
	b.resourceService().ReclaimRootAssignmentCaches(ctx, rep, RootAssignmentCacheRetentionSecondsLimit*time.Second, dryRun)
}
func (b *Broker) reclaimGrace() time.Duration { return b.Resources.Grace() }
func (b *Broker) reclaimGraceFor(r Record) time.Duration {
	return b.Resources.GraceFor(resourceTask(r))
}
func artifactRetention() time.Duration        { return resourcesvc.ArtifactRetention() }
func artifactRetentionState(state State) bool { return resourcesvc.ArtifactRetentionState(state) }
func validateGateGoCache(taskDir, path string) error {
	return resourcesvc.ValidateGateGoCache(taskDir, path)
}
func (b *Broker) preparedResourceLease(ctx context.Context, req LeaseRequest, w ledger.LeaseRow) (bool, error) {
	return b.resourceService().PreparedLease(ctx, req.RequestID, w)
}
func (b *Broker) dropRefusedResourceWaiter(ctx context.Context, req LeaseRequest, err error) {
	if !resourcesvc.IsChangedMeasurementRefusal(err) {
		_, _ = b.moveOwnerLease(ctx, LeaseOwner{Resource: req.Resource, RequestID: req.RequestID}, "refused")
	}
}
func (b *Broker) gateScratch(taskID string) GateScratch { return b.Resources.GateScratch(taskID) }
