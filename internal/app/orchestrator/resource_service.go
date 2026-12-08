package orchestrator

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"runtime"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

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

	path := (brokerstate.CallbackFiles{Dir: r.Dir}).Lock()
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "unknown"
	}
	held, err := brokerstate.LockHeld(path)
	if err != nil {
		return "unknown"
	}
	if held {
		return "present"
	}
	pgid := r.Callback.PGID
	presence := brokerstate.CallbackGroupPresence(pgid)
	// XNU will only reissue a PID after releasing that number from its
	// process-group table. Read the new leader's identity after the lock is
	// free so a reused numeric PGID cannot keep a completed callback alive.
	if runtime.GOOS == "darwin" && presence != "absent" && r.State.Terminal() &&
		r.Callback.PID == pgid && r.Callback.LeaderStart != 0 && brokerstate.SameGroup(pgid, pgid) &&
		p.b.LeaderStart(pgid) > r.Callback.LeaderStart {
		return "absent"
	}
	return presence
}

func (b *Broker) ResourceService() *resourcesvc.Service {
	b.Resources.Bind(func() resourcesvc.Store { return b.Store }, resourceTaskSource{b}, resourceOwnerEvidence{b}, resourcesvc.Timing{
		Now: b.Now, Record: outboxsvc.RecordContext, SweepTimeout: beatsvc.ReclaimDeadline,
		LeaseKind: brokerstate.ResourceCompile, LeaseKey: brokerstate.CompileKey, LeasePoll: brokerstate.LeaseRetry * time.Second, WaiterTTL: brokerstate.WaiterSilence,
	}, resourcesvc.AdmissionRecovery{
		ProcessTableStalled: func() bool {
			_, stalled := beatsvc.ProcessTableReadStatus()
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
	return brokerstate.ResourceTask(r), err
}

func (p resourceTaskSource) DecodeTask(raw json.RawMessage) (resourcesvc.Task, error) {
	r, err := brokerstate.Decode(raw)
	if err != nil {
		return resourcesvc.Task{}, err
	}
	if !model.IsTaskID(r.ID) {
		return resourcesvc.Task{}, model.NotFoundTask()
	}
	return brokerstate.ResourceTask(r), nil
}

func (p resourceTaskSource) ReadRoot(ctx context.Context, id string) (model.RootAssignment, error) {
	return p.b.RootAssignmentByID(ctx, id)
}

func (p resourceTaskSource) RootDirectory() string { return p.b.AssignmentRoot() }

func (p resourceTaskSource) GateArtifactsVerified(id string, result contract.WorkGateResult) bool {
	return p.b.ValidateGateArtifacts(id, result) == nil
}

func resourceMutator(b *Broker, result *brokerstate.Record) resourcesvc.MutateTask {
	return func(ctx context.Context, id, event string, change func(*resourcesvc.Task) error) (resourcesvc.Task, error) {
		next, err := b.Mutate(ctx, id, event, func(r *brokerstate.Record) error {
			t := brokerstate.ResourceTask(*r)
			if err := change(&t); err != nil {
				return err
			}
			r.Callback, r.SharedGoCache = t.Callback, t.SharedGoCache
			return nil
		})
		*result = next
		return brokerstate.ResourceTask(next), err
	}
}

type resourceOwnerEvidence struct{ b *Broker }

func (p resourceOwnerEvidence) ChildTabs(ctx context.Context) resourcesvc.TabEvidence {
	return brokerstate.ResourceTabs(p.b.Read(ctx))
}

func (p resourceOwnerEvidence) RootPresence(ctx context.Context, a model.RootAssignment) (bool, string, error) {
	var processErr error
	proof := beatsvc.RootCleanupWithOccupancy(p.b.Read(ctx), a, func(paths ...string) (string, error) {
		inside, err := p.b.Occupied(ctx, paths...)
		processErr = err
		return inside, err
	})
	return proof.Completion, proof.Owner, processErr
}

func (p resourceOwnerEvidence) Occupied(ctx context.Context, paths ...string) (string, error) {
	return p.b.Occupied(ctx, paths...)
}

func (p resourceOwnerEvidence) OccupancySnapshot(ctx context.Context) func(...string) (string, error) {
	return p.b.OccupancySnapshot(ctx)
}

func (p resourceOwnerEvidence) Uses(ctx context.Context, path string) (string, bool) {
	if p.b.Processes != nil && p.b.Processes.SupportsUses() {
		return p.b.Processes.Uses(ctx, path), true
	}
	return "", false
}

func (b *Broker) EnableTaskResources() error { return b.ResourceService().Enable(b.Dir) }

func (b *Broker) StopResourceWorkers(ctx context.Context) error {
	return b.Resources.StopWorkers(ctx)
}

func (b *Broker) CloseTaskResources() error {
	if b == nil || b.TaskLedger == nil {
		return nil
	}
	return b.ResourceService().Close()
}

func (b *Broker) AdmitHeavyResources(ctx context.Context) error {
	return b.ResourceService().AdmitHeavy(ctx)
}

func (b *Broker) SweepTaskResources(ctx context.Context, after string) (taskresources.Result, string, error) {
	return b.ResourceService().Sweep(ctx, after)
}

func (b *Broker) ArtifactsExpired(ctx context.Context, id string) (ledger.Reclaim, bool) {
	return b.ResourceService().ArtifactsExpired(ctx, id)
}

func (b *Broker) UseCallbackGoCache(ctx context.Context, id string) (taskresources.Allocation, error) {
	var updated brokerstate.Record
	return b.ResourceService().UseCallbackGoCache(ctx, id, resourceMutator(b, &updated))
}

func (b *Broker) PrepareCallbackResources(ctx context.Context, r brokerstate.Record) (brokerstate.Record, error) {
	updated := r
	next, err := b.ResourceService().PrepareCallback(ctx, brokerstate.ResourceTask(r), resourceMutator(b, &updated))
	if next.ID == "" {
		return brokerstate.Record{}, err
	}
	return updated, err
}

func (b *Broker) CallbackResourceMetadataNeeded(ctx context.Context, id string) bool {
	return b.ResourceService().CallbackMetadataNeeded(ctx, id)
}

func (b *Broker) CallbackResourcePresence(r brokerstate.Record) string {
	return (resourceOwnerEvidence{b}).CallbackPresence(brokerstate.ResourceTask(r))
}

func (b *Broker) ResourceUsePresence(ctx context.Context, path string) string {
	return b.ResourceService().UsePresence(ctx, path)
}

func (b *Broker) resourceOwner(ctx context.Context, kind, id string) (taskresources.OwnerState, error) {
	return b.ResourceService().Owner(ctx, kind, id)
}

func (b *Broker) RequestManagedResourceCleanup(ctx context.Context) {
	b.ResourceService().ScheduleCleanup(ctx, false)
}

func (b *Broker) SpawnWithGoCache(ctx context.Context, r brokerstate.Record, cwd, secret string, opened func()) brokerstate.Record {
	updated := r
	_, err := b.ResourceService().PrepareChildGoCache(ctx, brokerstate.ResourceTask(r), cwd, resourceMutator(b, &updated), func() bool {
		return len(dispatchsvc.CodexGitWritePaths(r, cwd)) > 0
	})
	if err == nil {
		r = updated
	} else {
		log.Printf("broker: task %s could not attach its Project Go cache: %v", r.ID, err)
	}
	return b.Spawn(ctx, r, cwd, secret, opened)
}

func (b *Broker) RegisterGateGoCache(ctx context.Context, r brokerstate.Record) error {
	return b.ResourceService().RegisterGateGoCache(ctx, brokerstate.ResourceTask(r))
}

func (b *Broker) RecordTaskGoCacheDecision(ctx context.Context, r brokerstate.Record, d resourcesvc.ReclaimDecision, at time.Time) {
	b.ResourceService().RecordGoCacheDecision(ctx, brokerstate.ResourceTask(r), d, at)
}

func (b *Broker) ReclaimTaskDir(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, now time.Time, dryRun bool) resourcesvc.ReclaimDecision {
	return b.ResourceService().ReclaimScratch(ctx, brokerstate.ResourceTabs(rd), brokerstate.ResourceTask(r), now, dryRun)
}

func (b *Broker) ReclaimTaskArtifacts(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, now time.Time, dryRun bool) resourcesvc.ReclaimDecision {
	return b.ResourceService().ReclaimArtifacts(ctx, brokerstate.ResourceTabs(rd), brokerstate.ResourceTask(r), now, dryRun)
}

func (b *Broker) ReclaimRootWorktrees(ctx context.Context, rep *resourcesvc.ReclaimReport, dryRun bool) {
	b.ResourceService().ReclaimRootWorktrees(ctx, rep, brokerstate.RootWorktreeRetentionSecondsLimit*time.Second, dryRun)
}

func (b *Broker) ReclaimRootAssignmentCaches(ctx context.Context, rep *resourcesvc.ReclaimReport, dryRun bool) {
	b.ResourceService().ReclaimRootAssignmentCaches(ctx, rep, brokerstate.RootAssignmentCacheRetentionSecondsLimit*time.Second, dryRun)
}

func (b *Broker) PreparedResourceLease(ctx context.Context, req brokerstate.LeaseRequest, w ledger.LeaseRow) (bool, error) {
	return b.ResourceService().PreparedLease(ctx, req.RequestID, w)
}

func (b *Broker) DropRefusedResourceWaiter(ctx context.Context, req brokerstate.LeaseRequest, err error) {
	if !resourcesvc.IsChangedMeasurementRefusal(err) {
		_, _ = b.MoveOwnerLease(ctx, dispatchsvc.LeaseOwner{Resource: req.Resource, RequestID: req.RequestID}, "refused")
	}
}
