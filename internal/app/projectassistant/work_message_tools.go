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

type WorkCancelTools interface {
	CancelWork(ctx context.Context, taskID, reason, idempotencyKey string) (pa.WorkLink, error)
}

// ListedProject is one registered Project on this machine that a Bot may name
// in dispatch_work's project field under the current turn's permission rules.
type ListedProject struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	DispatchProject  string `json:"dispatch_project"`
	Current          bool   `json:"current,omitempty"`
	ApprovalRequired bool   `json:"approval_required,omitempty"`
	AmbiguousName    bool   `json:"ambiguous_name,omitempty"`
}

type ProjectListTools interface {
	ListProjects(ctx context.Context) ([]ListedProject, error)
}

// WorkStatusView adds the report body and a read-only live Session observation
// beside the durable WorkLink returned by work_status(task_id).
type WorkStatusView struct {
	pa.WorkLink
	Report            string                     `json:"report,omitempty"`
	Session           *pa.WorkSessionObservation `json:"session,omitempty"`
	ProjectionPending bool                       `json:"projection_pending,omitempty"`
}

type WorkSessionObservationTools interface {
	WorkStatusWithSession(ctx context.Context, taskID string) (WorkStatusView, error)
}

type WorkReportFileTools interface {
	ReadWorkReportFile(ctx context.Context, taskID, name string) (pa.WorkReportFileContent, error)
}
