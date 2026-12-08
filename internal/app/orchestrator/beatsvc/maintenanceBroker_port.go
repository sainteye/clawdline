package beatsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
)

type maintenanceBroker interface {
	ProveWorkAutoCloseChild(ctx context.Context, r brokerstate.Record) string
	ResourceService() *resourcesvc.Service
}
