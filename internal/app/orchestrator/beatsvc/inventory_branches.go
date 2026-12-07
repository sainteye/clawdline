package beatsvc

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

type branchPresenceReader func(context.Context, string, string) (bool, bool)

// BranchPresence is a lazy reading for this projection only. Requested names
// and results are bounded by the records already selected for this repository;
// no branch evidence survives into the next request or a destructive sweep.
func (b *Maintenance) BranchPresence(records []brokerstate.Record) branchPresenceReader {
	requests := map[string][]string{}
	for _, r := range records {
		if r.State.Terminal() && r.Worktree != nil {
			requests[r.Worktree.Repository] = append(requests[r.Worktree.Repository], r.Worktree.Branch)
		}
	}
	readings := map[string]map[string]bool{}
	return func(ctx context.Context, repo, branch string) (bool, bool) {
		presence, read := readings[repo]
		if !read {
			// Even failure is remembered for this request, so it does not
			// retry the entire batch for every row. Individual reads retain
			// the old unknown/error behavior, including on older Git builds
			// or an argument list too large for the operating system.
			start := time.Now()
			presence, _ = b.tasks.Resources.Git.ReadBranchPresence(ctx, repo, requests[repo])
			if t := inventoryTimingOf(ctx); t != nil {
				t.Branches += time.Since(start)
			}
			readings[repo] = presence
		}
		if exists, known := presence[branch]; known {
			return exists, true
		}
		return b.branchExistsTimed(ctx, repo, branch)
	}
}

func (b *Maintenance) branchExistsTimed(ctx context.Context, repo, branch string) (bool, bool) {
	start := time.Now()
	exists, ok := b.tasks.Resources.Git.BranchExists(ctx, repo, branch)
	if t := inventoryTimingOf(ctx); t != nil {
		t.Branches += time.Since(start)
	}
	return exists, ok
}
