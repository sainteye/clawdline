package beatsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
)

// landedOnTarget is the landing proof a removal may rest on: the record says
// landed, it names a target, and git answers that the checkout's commit is on
// that target now.
func (b *Maintenance) landedOnTarget(ctx context.Context, r brokerstate.Record, head string, evidence map[string]any) bool {
	if r.Landing == nil || r.Landing.State != model.LandingLanded || r.Landing.Target == "" {
		return false
	}
	evidence["landing_state"] = r.Landing.State
	evidence["landing_target"] = r.Landing.Target
	evidence["landing_commit"] = r.Landing.Commit
	on, err := b.tasks.Resources.Git.IsAncestor(ctx, r.Worktree.Repository, head, "refs/heads/"+r.Landing.Target)
	if err != nil {
		evidence["landing_proof"] = err.Error()
		return false
	}
	evidence["head_on_target"] = on
	if tc, err := b.tasks.Resources.Git.RefCommit(ctx, r.Worktree.Repository, "refs/heads/"+r.Landing.Target); err == nil {
		evidence["target_commit"] = tc
	}
	return on
}
