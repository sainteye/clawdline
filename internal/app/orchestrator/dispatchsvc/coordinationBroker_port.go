package dispatchsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
)

type coordinationBroker interface {
	LaunchAcceptedRoot(ctx context.Context, a model.RootAssignment, req brokerstate.RootAssignmentRequest, dir string)
	ResolveRootOpener(ctx context.Context, a model.RootAssignment) (model.RootAssignment, error)
	ResourceService() *resourcesvc.Service
	RunRecorded(ctx context.Context, ids []int64) []outboxsvc.Result
}
