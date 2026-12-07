package beatsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

type beatCoordination interface {
	CollectGate(ctx context.Context, r brokerstate.Record) (bool, error)
	HandoffReceipt(ctx context.Context, h brokerstate.Handoff)
	Leases(ctx context.Context) ([]brokerstate.LeaseView, error)
	SweepHandoffPackagesDue(ctx context.Context)
	TendHandoffBoards(ctx context.Context, rd brokerstate.Reading) int
	TendRootDialogs(ctx context.Context, rd brokerstate.Reading) int
}
