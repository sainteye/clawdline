package dispatchsvc

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// handoffEnded says whether nothing still waits on this handoff's package.
func handoffEnded(h brokerstate.Handoff) bool {
	switch h.State {
	case brokerstate.HandoffSpawnFailed:
		return true
	case brokerstate.HandoffDelivered:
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

func (b *Coordination) SweepHandoffPackagesDue(ctx context.Context) {
	if !b.tasks.Resources.HandoffSweep.BeginIfDue(b.tasks.Now(), brokerstate.HandoffPackageSweepFirst, brokerstate.HandoffPackageSweepEvery) {
		return
	}
	go func() {
		defer b.tasks.Resources.HandoffSweep.Finish()
		sweep, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		_, _ = b.SweepHandoffPackages(sweep)
	}()
}

func (b *Coordination) SweepHandoffPackages(ctx context.Context) (resourcesvc.HandoffSweepReport, error) {
	return resourcesvc.SweepHandoffPackages(ctx, b.HandoffRoot(), b.tasks.Now,
		brokerstate.HandoffPackageRetentionSecondsLimit*time.Second, brokerstate.HandoffPackageSweepLimit, handoffPackageSource{b})
}

type handoffPackageSource struct{ b *Coordination }

func (p handoffPackageSource) ValidID(id string) bool { return brokerstate.UuidShape.MatchString(id) }

func (p handoffPackageSource) ReadPackage(ctx context.Context, id string) (resourcesvc.HandoffPackage, error) {
	row, err := p.b.tasks.Store.Handovers.ReadOpened(ctx, ledger.TableHandoffs, id)
	if err != nil {
		return resourcesvc.HandoffPackage{}, err
	}
	h, err := brokerstate.DecodeHandoff(row)
	if err != nil {
		return resourcesvc.HandoffPackage{}, err
	}
	return resourcesvc.HandoffPackage{ID: h.ID, Dir: h.Dir, UpdatedAt: row.UpdatedAt, Ended: handoffEnded(h)}, nil
}

func (p handoffPackageSource) RecordRemoval(ctx context.Context, id string, at int64) error {
	_, err := p.b.UpdateHandoff(ctx, id, "handoff.package_removed", func(x *brokerstate.Handoff) { x.PackageRemovedAt = at })
	return err
}
