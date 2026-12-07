package taskresources

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// Store is the narrow persistence seam for task resources and cleanup
// idempotency receipts.
type Store interface {
	receipt.Claimer
	LookupReceipt(ctx context.Context, k receipt.Key) (receipt.Claim, error)
	ResourceRepository
}

// ResourceRepository persists managed resources and their cleanup state.
type ResourceRepository interface {
	RegisterTaskResource(ctx context.Context, r taskresource.Resource) error
	TaskResource(ctx context.Context, id string) (taskresource.Resource, error)
	TaskResourcePage(ctx context.Context, after string, limit int, activeOnly bool) ([]taskresource.Resource, string, error)
	TaskResourcesByOwnerPage(ctx context.Context, kind, id, after string) ([]taskresource.Resource, string, error)
	UpdateTaskResource(ctx context.Context, id, event string, at time.Time, change func(*taskresource.Resource) error) (taskresource.Resource, error)
}
