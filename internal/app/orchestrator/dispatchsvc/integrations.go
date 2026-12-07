package dispatchsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/domain/project"
	"github.com/sainteye/clawdline/internal/domain/workflow"
)

func (b *Service) integrationInstructions(ctx context.Context, root string) (string, error) {
	if b.host.Launch == nil {
		return "", nil
	}
	return b.host.Launch.IntegrationInstructions(ctx, root)
}

// RecordAudience classifies a broker task record so spawned children and gate
// checkers do not receive interactive Root-only instructions.
func RecordAudience(r brokerstate.Record) project.LaunchAudience {
	if r.Gate != nil || r.Kind == brokerstate.TaskKindVerificationGate {
		return project.AudienceGateChecker
	}
	return project.AudienceChild
}

func (b *Service) PrepareWorkflow(ctx context.Context, root, parent string) (workflow.Prepared, error) {
	return b.prepareWorkflowForAudience(ctx, root, parent, project.AudienceRoot)
}

func (b *Service) prepareWorkflowForAudience(ctx context.Context, root, parent string, audience project.LaunchAudience) (workflow.Prepared, error) {
	if b.host.Launch == nil || !b.host.Launch.SupportsWorkflow() {
		return workflow.Prepared{}, nil
	}
	return b.host.Launch.PrepareWorkflow(ctx, root, "", parent, audience)
}
