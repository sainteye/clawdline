package beatsvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/repository"
)

func (b *Service) PreserveBotWork(ctx context.Context, r brokerstate.Record) (*brokerstate.WorkPreservation, error) {
	w := r.Worktree
	if _, err := os.Lstat(w.Path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if w.Detached || w.Branch != resourcesvc.BranchName(r.ID) || !resourcesvc.OwnedPath(b.tasks.WorktreeRoot(), w.Path, r.ID) {
		return nil, errors.New("the checkout does not match this task")
	}
	entry, err := b.maintenance.listedCheckout(ctx, w.Repository, w.Path)
	if err != nil {
		return nil, err
	}
	if entry == nil {
		return nil, errors.New("the repository does not list this checkout")
	}
	if nested, err := b.tasks.Resources.Git.NestedRepository(w.Path); err != nil || nested != "" {
		return nil, errors.New("a nested repository may hold changes outside the snapshot")
	}
	if filtered, err := b.tasks.Resources.Git.Filtered(ctx, w.Path); err != nil || filtered {
		return nil, errors.New("the checkout's content filters prevent a reliable snapshot")
	}
	snap, staged, err := b.tasks.Resources.Git.SnapshotWorkerCheckout(ctx, w.Path)
	if err != nil {
		return nil, err
	}

	// If settlement was interrupted after update-ref, the live index is
	// still the worker's original index. Recognize that version on retry.
	title := "Preserve work from Clawdline task " + r.ID
	marker := title + "\n\nStaged tree: " + staged
	message, err := b.tasks.Resources.Git.CommitMessage(ctx, w.Repository, snap.Head)
	if err != nil {
		return nil, err
	}
	saved := &brokerstate.WorkPreservation{Branch: w.Branch, Base: snap.Head}
	if !snap.Dirty() && strings.TrimSpace(message) == marker && entry.Branch == "refs/heads/"+w.Branch {
		saved.Base, saved.Commit = "", snap.Head
		return saved, nil
	}
	if !snap.Dirty() && staged == snap.HeadTree {
		return nil, nil
	}
	check, checkStaged, err := b.tasks.Resources.Git.SnapshotWorkerCheckout(ctx, w.Path)
	if err != nil {
		return nil, err
	}
	if check != snap || checkStaged != staged {
		return nil, errors.New("the checkout changed during preservation")
	}

	if entry.Branch == "refs/heads/"+w.Branch && !entry.Locked {
		base := snap.Head
		if staged != snap.HeadTree && staged != snap.Tree {
			base, err = b.tasks.Resources.Git.CommitTree(ctx, w.Repository, staged, base, title+" (staged version)")
		}
		if err == nil {
			var tip string
			tip, err = b.tasks.Resources.Git.CommitTree(ctx, w.Repository, snap.Tree, base, marker)
			if err == nil {
				err = b.tasks.Resources.Git.AdvanceBranch(ctx, w.Repository, w.Branch, snap.Head, tip)
				if err == nil {
					saved.Base, saved.Commit = "", tip
					return saved, nil
				}
			}
		}
	}
	return b.saveWorkerPatches(ctx, r, snap, staged, saved)
}

func (b *Service) saveWorkerPatches(ctx context.Context, r brokerstate.Record, snap repository.Snapshot, staged string, saved *brokerstate.WorkPreservation) (*brokerstate.WorkPreservation, error) {
	parent := filepath.Join(b.maintenance.ReclaimedDir(), r.ID)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(parent, ".worker-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	key := sha256.Sum256([]byte(snap.Head + "\n" + snap.Tree + "\n" + staged))
	dir := filepath.Join(parent, fmt.Sprintf("worker-%x", key))
	repo := r.Worktree.Repository
	save := func(tree, name string) (string, error) {
		patch, err := b.tasks.Resources.Git.BinaryDiff(ctx, repo, snap.Head, tree)
		if err != nil {
			return "", err
		}
		proved, err := b.tasks.Resources.Git.ApplyToTree(ctx, repo, snap.Head, patch)
		if err != nil || proved != tree {
			return "", errors.New("the recovery patch could not reproduce its snapshot")
		}
		return filepath.Join(dir, name), brokerstate.WriteFileSync(filepath.Join(tmp, name), patch)
	}
	saved.Patch, err = save(snap.Tree, "worktree.patch")
	if err == nil && staged != snap.HeadTree && staged != snap.Tree {
		saved.StagedPatch, err = save(staged, "staged.patch")
	}
	if err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, dir); err != nil {
		// Another settlement attempt may already have published the same
		// snapshot. Reuse it only if the patches read back byte for byte.
		for _, path := range []string{saved.Patch, saved.StagedPatch} {
			if path == "" {
				continue
			}
			want, readErr := os.ReadFile(filepath.Join(tmp, filepath.Base(path)))
			got, savedErr := os.ReadFile(path)
			if readErr != nil || savedErr != nil || !bytes.Equal(want, got) {
				return nil, err
			}
		}
	}
	return saved, nil
}

func LogWorkerPreservationFailure(id string, err error) {
	var refusal model.Refusal
	if errors.As(err, &refusal) && refusal.Code == "work_preservation_unavailable" {
		log.Printf("orchestrator: task %s: %v", id, err)
	}
}
