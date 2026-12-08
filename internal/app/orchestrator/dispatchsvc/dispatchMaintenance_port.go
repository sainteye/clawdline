package dispatchsvc

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
)

type dispatchMaintenance interface {
	ReadOnlyEvidence(ctx context.Context, id string, state model.State) (readOnly bool, wrote string)
	MarkReclaim(ctx context.Context, d resourcesvc.ReclaimDecision, at time.Time) error
	ReadInventory(ctx context.Context, project string, claims []string) (outboxsvc.Inventory, error)
	Settlement(ctx context.Context, r brokerstate.Record) (brokerstate.BranchHead, brokerstate.LandingSettlement, int)
	UnopenedEvidence(ctx context.Context, id string, state model.State) (unopened bool, wrote string)
}
