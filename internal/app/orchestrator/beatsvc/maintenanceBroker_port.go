package beatsvc

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
)

type maintenanceBroker interface {
	ProveWorkAutoCloseChild(ctx context.Context, r brokerstate.Record) string
	ReclaimRootAssignmentCaches(ctx context.Context, rep *resourcesvc.ReclaimReport, dryRun bool)
	ReclaimRootWorktrees(ctx context.Context, rep *resourcesvc.ReclaimReport, dryRun bool)
	ReclaimTaskArtifacts(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, now time.Time, dryRun bool) resourcesvc.ReclaimDecision
	ReclaimTaskDir(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, now time.Time, dryRun bool) resourcesvc.ReclaimDecision
	RecordTaskGoCacheDecision(ctx context.Context, r brokerstate.Record, d resourcesvc.ReclaimDecision, at time.Time)
	ResourceService() *resourcesvc.Service
	ResourceUsePresence(ctx context.Context, path string) string
}
