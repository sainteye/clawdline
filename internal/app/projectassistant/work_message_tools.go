package projectassistant

import (
	"context"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// WorkMessageTools lets a Bot conversation message a running work Session it
// dispatched. The host binds the execution actor; the model names only the task.
type WorkMessageTools interface {
	MessageWork(ctx context.Context, taskID, text, idempotencyKey string) (pa.WorkMessageReceipt, error)
}

type WorkCloseTools interface {
	CloseWork(ctx context.Context, taskID string, reportRound int) (pa.WorkLink, error)
}

// WorkStatusView adds a read-only live Session observation beside the durable
// WorkLink returned by work_status(task_id).
type WorkStatusView struct {
	pa.WorkLink
	Session *pa.WorkSessionObservation `json:"session,omitempty"`
}

type WorkSessionObservationTools interface {
	WorkStatusWithSession(ctx context.Context, taskID string) (WorkStatusView, error)
}
