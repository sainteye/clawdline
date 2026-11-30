package orchestrator

import (
	"context"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/projects"
)

// ModelAdmission is the Broker's view of what each assistant offers.
type ModelAdmission struct {
	// ModelOffered answers whether assistant's own model list offers model,
	// and the values it does offer. It must answer at once and say offered
	// when no such list is at hand: only a list proves a model is gone. Nil
	// admits every model and leaves the check to the child's launch.
	ModelOffered func(assistant, model string) (offered bool, available []string)
}

// checkChildLaunch refuses, before a task, a checkout or a tab exists, a
// child this machine cannot open (capability.go, broker-design #43) or a
// model its assistant does not offer, naming the values it does.
func (b *Broker) checkChildLaunch(ctx context.Context, record Record) error {
	if projects.OwnedAssistant(record.Assistant) {
		if !b.ownedChildAvailableFor(ctx, record.Assistant) {
			return refuse(http.StatusUnprocessableEntity, "provider_permission_unsupported",
				"Antigravity owned dispatch is unavailable.")
		}
	} else if err := b.checkChildCapability(ctx); err != nil {
		return err
	}
	if available, refused := b.modelNotOffered(record.Assistant, record.Model); refused {
		return refuseWith(http.StatusUnprocessableEntity, "model_not_offered",
			"The model this task would run is not one the assistant offers; nothing was recorded or opened. Name one of available, or change the saved default.",
			map[string]any{"assistant": record.Assistant, "model": b.effectiveModel(record.Assistant, record.Model), "available": available})
	}
	return nil
}

// effectiveModel is the model a child is launched with: the one the task
// names, else the machine's saved default (spawn applies the same rule).
func (b *Broker) effectiveModel(assistant, model string) string {
	if model == "" && b.DefaultModel != nil {
		model = b.DefaultModel(assistant)
	}
	return model
}

// modelNotOffered reports a model the assistant's own list does not offer,
// with the values it does, so a dispatch is refused before a task, a checkout
// or a tab exists rather than by the child's launch.
func (b *Broker) modelNotOffered(assistant, model string) ([]string, bool) {
	model = b.effectiveModel(assistant, model)
	if b.ModelOffered == nil || model == "" {
		return nil, false
	}
	offered, available := b.ModelOffered(assistant, model)
	return available, !offered
}
