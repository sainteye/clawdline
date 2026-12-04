package projectassistant

import (
	"context"

	"github.com/sainteye/clawdline/internal/domain/work"
)

type DiscoveryRequest struct {
	Action         string                 `json:"action"`
	Query          string                 `json:"query,omitempty"`
	Offset         int                    `json:"offset,omitempty"`
	AfterWorkID    string                 `json:"after_work_id,omitempty"`
	AfterWorkTime  int64                  `json:"after_work_time,omitempty"`
	ProjectID      string                 `json:"project_id,omitempty"`
	RoundID        string                 `json:"round_id,omitempty"`
	ID             string                 `json:"idempotency_key,omitempty"`
	Profile        *work.DiscoveryProfile `json:"profile,omitempty"`
	Focus          string                 `json:"focus,omitempty"`
	TimeBudget     int                    `json:"time_budget,omitempty"`
	LookingAt      string                 `json:"looking_at,omitempty"`
	Title          string                 `json:"title,omitempty"`
	Description    string                 `json:"description,omitempty"`
	Acceptance     string                 `json:"acceptance,omitempty"`
	Finding        *work.DiscoveryFinding `json:"finding,omitempty"`
	BeforeOutputID string                 `json:"before_output_id,omitempty"`
	SameSurface    bool                   `json:"same_surface,omitempty"`
	AfterOutputID  string                 `json:"after_output_id,omitempty"`
	Reason         string                 `json:"reason,omitempty"`
}

type DiscoveryTools interface {
	DiscoveryAvailable(worker bool) bool
	Discovery(context.Context, DiscoveryRequest) (any, error)
}
