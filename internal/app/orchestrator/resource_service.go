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
		p.b.Dispatch.LeaderStart(pgid) > r.Callback.LeaderStart {
		return "absent"
	}
	return presence
}

func (b *Broker) ResourceService() *resourcesvc.Service {
	if b == nil || b.Ledger == nil {
		return nil
	}
	b.Ledger.Resources.Bind(func() resourcesvc.Store { return b.Ledger.Store.ResourceStore() }, resourceTaskSource{b}, resourceOwnerEvidence{b}, resourcesvc.Timing{
		Now: b.Ledger.Now, Record: outboxsvc.RecordContext, SweepTimeout: beatsvc.ReclaimDeadline,
		LeaseKind: brokerstate.ResourceCompile, LeaseKey: brokerstate.CompileKey, LeasePoll: brokerstate.LeaseRetry * time.Second, WaiterTTL: brokerstate.WaiterSilence,
	}, resourcesvc.AdmissionRecovery{
		ProcessTableStalled: func() bool {
			_, stalled := beatsvc.ProcessTableReadStatus()
			return stalled
		},
		Reclaim: func(ctx context.Context) error {
			_, err := b.Maintenance.Reclaim(ctx, false)
			return err
		},
	})
	return &b.Ledger.Resources
}

type resourceTaskSource struct{ b *Broker }

func (p resourceTaskSource) ReadTask(ctx context.Context, id string) (resourcesvc.Task, error) {
	r, _, err := p.b.Ledger.Record(ctx, id)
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
	return p.b.Coordination.RootAssignmentByID(ctx, id)
}

func (p resourceTaskSource) RootDirectory() string { return p.b.Coordination.AssignmentRoot() }

func (p resourceTaskSource) GateArtifactsVerified(id string, result contract.WorkGateResult) bool {
	return p.b.Coordination.ValidateGateArtifacts(id, result) == nil
}

func resourceMutator(ledger *brokerstate.TaskLedger, result *brokerstate.Record) resourcesvc.MutateTask {
	return func(ctx context.Context, id, event string, change func(*resourcesvc.Task) error) (resourcesvc.Task, error) {
		next, err := ledger.Mutate(ctx, id, event, func(r *brokerstate.Record) error {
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
	return brokerstate.ResourceTabs(p.b.Beat.Read(ctx))
}

func (p resourceOwnerEvidence) RootPresence(ctx context.Context, a model.RootAssignment) (bool, string, error) {
	var processErr error
	proof := beatsvc.RootCleanupWithOccupancy(p.b.Beat.Read(ctx), a, func(paths ...string) (string, error) {
		inside, err := p.b.Maintenance.Occupied(ctx, paths...)
		processErr = err
		return inside, err
	})
	return proof.Completion, proof.Owner, processErr
}

func (p resourceOwnerEvidence) Occupied(ctx context.Context, paths ...string) (string, error) {
	return p.b.Maintenance.Occupied(ctx, paths...)
}

func (p resourceOwnerEvidence) OccupancySnapshot(ctx context.Context) func(...string) (string, error) {
	return p.b.Maintenance.OccupancySnapshot(ctx)
}

func (p resourceOwnerEvidence) Uses(ctx context.Context, path string) (string, bool) {
	if p.b.Host.Processes != nil && p.b.Host.Processes.SupportsUses() {
		return p.b.Host.Processes.Uses(ctx, path), true
	}
	return "", false
}

func (b *Broker) UseCallbackGoCache(ctx context.Context, id string) (taskresources.Allocation, error) {
	var updated brokerstate.Record
	return b.ResourceService().UseCallbackGoCache(ctx, id, resourceMutator(b.Ledger, &updated))
}

func (b *Broker) PrepareCallbackResources(ctx context.Context, r brokerstate.Record) (brokerstate.Record, error) {
	updated := r
	next, err := b.ResourceService().PrepareCallback(ctx, brokerstate.ResourceTask(r), resourceMutator(b.Ledger, &updated))
	if next.ID == "" {
		return brokerstate.Record{}, err
	}
	return updated, err
}

func (b *Broker) CallbackResourcePresence(r brokerstate.Record) string {
	return (resourceOwnerEvidence{b}).CallbackPresence(brokerstate.ResourceTask(r))
}

func (b *Broker) SpawnWithGoCache(ctx context.Context, r brokerstate.Record, cwd, secret string, opened func()) brokerstate.Record {
	updated := r
	_, err := b.ResourceService().PrepareChildGoCache(ctx, brokerstate.ResourceTask(r), cwd, resourceMutator(b.Ledger, &updated), func() bool {
		return len(dispatchsvc.CodexGitWritePaths(r, cwd)) > 0
	})
	if err == nil {
		r = updated
	} else {
		log.Printf("broker: task %s could not attach its Project Go cache: %v", r.ID, err)
	}
	return b.Dispatch.Spawn(ctx, r, cwd, secret, opened)
}
