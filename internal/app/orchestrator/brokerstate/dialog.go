package brokerstate

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
)

// LeftAtDialog is whether r is a child left at a dialog.
func (r Record) LeftAtDialog() bool {
	return r.ChildBackend != "owned" && r.State == model.StateSpawning && !r.AwaitingDialogSince.IsZero()
}
