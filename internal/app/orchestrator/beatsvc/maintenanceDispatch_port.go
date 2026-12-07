package beatsvc

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

type maintenanceDispatch interface {
	ReclaimCallback(ctx context.Context, r brokerstate.Record, now time.Time, dryRun bool) brokerstate.ReclaimDecision
}
