package resourcesvc

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/task"
)

// Task is the resource service's view of a broker task. Conversation routing,
// admission configuration and other execution data remain in the broker.
type Task struct {
	ID, Repository, ProjectDir, Dir string
	Kind, Assistant, PermissionMode string
	State                           model.State
	Callback                        *model.Callback
	Gate                            *GateIdentity
	Worktree                        *Checkout
	Landing                         *LandingEvidence
	Result                          *task.Result
	ReviewEndReason                 string
	HasReview                       bool
	ReadOnly                        bool
	Verdict                         string
	ChildTerminalID, ChildBackend   string
	SharedGoCache                   *ChildGoCache
	SpawnedAt, FinishedAt           time.Time
}

type GateIdentity struct {
	RoundID, CandidateCommit, CandidateTree, CriteriaDigest string
	CriteriaVersion                                         int64
}

type Checkout struct{ Path string }

type LandingEvidence struct {
	State model.LandingState
	At    time.Time
}

// MutateTask applies a resource attachment to the current durable task.
type MutateTask func(ctx context.Context, id, event string, change func(*Task) error) (Task, error)

func ended(r Task) time.Time {
	at := r.FinishedAt
	if r.Landing != nil && r.Landing.At.After(at) {
		at = r.Landing.At
	}
	return at
}
