package resourcesvc

import (
	"context"
	"encoding/json"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/repository"
)

// RunWorktreeEffect makes the checkout, or finds it already made — the branch
// at that path in the repository's own worktree list is the answer to "did the
// first attempt happen".
func (s *Service) RunWorktreeEffect(ctx context.Context, e ledger.Effect) (state, outcome string, events []ledger.Event) {
	var w model.WorktreeEffect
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
	if s.Git == nil {
		return ledger.EffectFailed, "this daemon has no git port",
			[]ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(nil)}}
	}
	if DirExists(w.Path) {
		entries, err := s.Git.Worktrees(ctx, w.Repository)
		if err != nil {
			return ledger.EffectFailed, "could not verify existing checkout: " + err.Error(),
				[]ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(map[string]any{"error": err.Error()})}}
		}
		entry, ok := findWorktreeEntry(entries, w.Path)
		if w.Detached {
			if ok && !entry.Prunable && entry.Detached && entry.Head == w.Base {
				return ledger.EffectDone, "already there",
					[]ledger.Event{{Kind: "task.worktree.added", Subject: e.Subject, Payload: payload(map[string]any{"already": true})}}
			}
			return ledger.EffectFailed, "the detached checkout path is taken by something else",
				[]ledger.Event{{Kind: "task.worktree.failed", Subject: e.Subject, Payload: payload(nil)}}
		}
		if ok && !entry.Prunable && !entry.Detached && w.Branch != "" && entry.Branch == "refs/heads/"+w.Branch {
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

func findWorktreeEntry(entries []repository.WorktreeEntry, path string) (repository.WorktreeEntry, bool) {
	wantClean := filepath.Clean(path)
	wantReal := ""
	if resolved, err := filepath.EvalSymlinks(wantClean); err == nil {
		wantReal = filepath.Clean(resolved)
	}
	for _, entry := range entries {
		entryClean := filepath.Clean(entry.Path)
		if entryClean == wantClean || (wantReal != "" && entryClean == wantReal) {
			return entry, true
		}
		if resolved, err := filepath.EvalSymlinks(entryClean); err == nil {
			entryReal := filepath.Clean(resolved)
			if entryReal == wantClean || (wantReal != "" && entryReal == wantReal) {
				return entry, true
			}
		}
	}
	return repository.WorktreeEntry{}, false
}
