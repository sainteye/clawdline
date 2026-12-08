package resourcesvc

import (
	"context"
	"encoding/json"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/domain/ledger"
)

type worktreeEffectPayload struct {
	Repository string `json:"repository"`
	Path       string `json:"path"`
	Branch     string `json:"branch"`
	Base       string `json:"base"`
	Detached   bool   `json:"detached,omitempty"`
}

// RunWorktreeEffect makes the checkout, or finds it already made — the branch
// at that path is the answer to "did the first attempt happen".
func (s *Service) RunWorktreeEffect(ctx context.Context, e ledger.Effect) (state, outcome string, events []ledger.Event) {
	var w worktreeEffectPayload
	if err := json.Unmarshal(e.Payload, &w); err != nil {
		return ledger.EffectFailed, "unreadable effect: " + err.Error(), nil
	}
	payload := func(extra map[string]any) json.RawMessage {
		body := map[string]any{"task": e.Subject, "path": w.Path, "branch": w.Branch}
		for k, v := range extra {
			body[k] = v
		}
		out, _ := json.Marshal(body)
		return out
	}
	if DirExists(w.Path) {
		if w.Detached {
			if entries, err := s.Git.Worktrees(ctx, w.Repository); err == nil {
				for _, entry := range entries {
					if filepath.Clean(entry.Path) == filepath.Clean(w.Path) && entry.Detached && entry.Head == w.Base {
						return ledger.EffectDone, "already there",
							[]ledger.Event{{Kind: "task.worktree.added", Subject: e.Subject, Payload: payload(map[string]any{"already": true})}}
					}
				}
			}
			return ledger.EffectFailed, "the detached checkout path is taken by something else",
				[]ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(nil)}}
		}
		if exists, known := s.Git.BranchExists(ctx, w.Repository, w.Branch); known && exists {
			return ledger.EffectDone, "already there",
				[]ledger.Event{{Kind: "task.worktree.added", Subject: e.Subject, Payload: payload(map[string]any{"already": true})}}
		}
		return ledger.EffectFailed, "the checkout path is taken by something else",
			[]ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(nil)}}
	}
	if w.Detached {
		if err := s.Git.AddDetachedWorktree(ctx, w.Repository, w.Path, w.Base); err != nil {
			return ledger.EffectFailed, err.Error(),
				[]ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(map[string]any{"error": err.Error()})}}
		}
		return ledger.EffectDone, "added",
			[]ledger.Event{{Kind: "task.worktree.added", Subject: e.Subject, Payload: payload(nil)}}
	}
	if err := s.Git.AddWorktree(ctx, w.Repository, w.Path, w.Branch, w.Base); err != nil {
		return ledger.EffectFailed, err.Error(),
			[]ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(map[string]any{"error": err.Error()})}}
	}
	return ledger.EffectDone, "added",
		[]ledger.Event{{Kind: "task.worktree.added", Subject: e.Subject, Payload: payload(nil)}}
}
