// Package workv2 holds pure Work v2 business policies, formatting, and
// consumer-owned read boundaries with zero internal/adapters imports.
package workv2

import (
	"context"

	"github.com/sainteye/clawdline/internal/domain/work"
)

const (
	TitleLimit       = 240
	DescriptionLimit = 64 << 10

	MediaTypePNG  = "image/png"
	MediaTypeJPEG = "image/jpeg"

	PlanReviewTitle = "Plan review"

	FieldTitle          = "title"
	FieldDescription    = "description"
	FieldAcceptance     = "acceptance_criteria"
	FieldReviewRequired = "review_required"
)

// PolicyError is a typed domain/application refusal produced by pure workv2
// validation and merge policies before mapping to HTTP transport errors.
type PolicyError struct {
	Status     int
	Code       string
	Message    string
	RawMessage bool
	Fields     []string
}

func (e *PolicyError) Error() string { return e.Message }

// ItemReader is the consumer-owned read boundary for Work v2 items.
// *store.Store satisfies this interface implicitly while preserving the
// single SQLite database and shared read/write pool.
type ItemReader interface {
	WorkV2Item(ctx context.Context, id string) (work.ItemV2, error)
	WorkV2Items(ctx context.Context, project, owner, status, search string, limit int) ([]work.ItemV2, bool, error)
	WorkV2Assignments(ctx context.Context, workID string) ([]work.AssignmentV2, error)
	WorkV2Documents(ctx context.Context, workID string) ([]work.DocumentV2, error)
	WorkV2Images(ctx context.Context, workID string) ([]work.ImageV2, error)
	WorkV2Steps(ctx context.Context, workID string) ([]work.StepV2, error)
	WorkV2Events(ctx context.Context, workID string, after int64, limit int) ([]work.EventV2, error)
	WorkV2Proposals(ctx context.Context, state string, limit int) ([]work.ProposalV2, bool, error)
	WorkV2AwaitedAssignments(ctx context.Context) ([]work.AssignmentV2, error)
}

func policyErr(status int, code, message string) error {
	return &PolicyError{Status: status, Code: code, Message: message}
}
