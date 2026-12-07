package orchestrator

import (
	"context"

	"github.com/sainteye/clawdline/internal/domain/project"
	"github.com/sainteye/clawdline/internal/domain/workflow"
)

func (b *Broker) integrationInstructions(ctx context.Context, root string) (string, error) {
	if b.Launch == nil {
		return "", nil
	}
	return b.Launch.IntegrationInstructions(ctx, root)
}

// RecordAudience classifies a broker task record so spawned children and gate
// checkers do not receive interactive Root-only instructions.
func RecordAudience(r Record) project.LaunchAudience {
	if r.Gate != nil || r.Kind == TaskKindVerificationGate {
		return project.AudienceGateChecker
	}
	return project.AudienceChild
}

func (b *Broker) prepareWorkflow(ctx context.Context, root, parent string) (workflow.Prepared, error) {
	return b.prepareWorkflowForAudience(ctx, root, parent, project.AudienceRoot)
}

func (b *Broker) prepareWorkflowForAudience(ctx context.Context, root, parent string, audience project.LaunchAudience) (workflow.Prepared, error) {
	if b.Launch == nil || !b.Launch.SupportsWorkflow() {
		return workflow.Prepared{}, nil
	}
	return b.Launch.PrepareWorkflow(ctx, root, "", parent, audience)
}
