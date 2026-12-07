package dispatchsvc

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

type dispatchMaintenance interface {
	ReadOnlyEvidence(ctx context.Context, id string, state brokerstate.State) (readOnly bool, wrote string)
	MarkReclaim(ctx context.Context, d brokerstate.ReclaimDecision, at time.Time) error
	ReadInventory(ctx context.Context, project string, claims []string) (brokerstate.Inventory, error)
	Settlement(ctx context.Context, r brokerstate.Record) (brokerstate.BranchHead, brokerstate.LandingSettlement, int)
	UnopenedEvidence(ctx context.Context, id string, state brokerstate.State) (unopened bool, wrote string)
}
