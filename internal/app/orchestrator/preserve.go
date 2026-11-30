package orchestrator

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/git"
)

// WorkPreservation is the broker's recovery receipt for a Bot worker.
// A patch applies to Base. Commit is the work-in-progress tip on Branch.
type WorkPreservation struct {
	Branch      string `json:"branch"`
	Base        string `json:"base,omitempty"`
	Commit      string `json:"commit,omitempty"`
	Patch       string `json:"patch,omitempty"`
	StagedPatch string `json:"staged_patch,omitempty"`
}

func (p WorkPreservation) summary() string {
	if p.Commit != "" {
		return fmt.Sprintf("Saved uncommitted work on branch %s as WIP commit %s. / 未提交的工作已保存至分支 %s 的 WIP commit %s。",
			p.Branch, p.Commit, p.Branch, p.Commit)
	}
	if p.StagedPatch != "" {
		return fmt.Sprintf("Saved recovery patches against %s for branch %s. Working files: %s. Staged files: %s. / 已保存工作檔案和暫存區的復原 patch。",
			p.Base, p.Branch, p.Patch, p.StagedPatch)
	}
	return fmt.Sprintf("Saved uncommitted work for branch %s in %s, based on %s. / 未提交的工作已保存為復原 patch。",
		p.Branch, p.Patch, p.Base)
}

func (b *Broker) preserveBotWork(ctx context.Context, r Record) (*WorkPreservation, error) {
	w := r.Worktree
	if _, err := os.Lstat(w.Path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if w.Detached || w.Branch != BranchName(r.ID) || !ownedPath(b.WorktreeRoot(), w.Path, r.ID) {
		return nil, errors.New("the checkout does not match this task")
	}
	entry, err := b.listedCheckout(ctx, w.Repository, w.Path)
	if err != nil {
		return nil, err
	}
	if entry == nil {
		return nil, errors.New("the repository does not list this checkout")
	}
	if nested, err := git.NestedRepository(w.Path); err != nil || nested != "" {
		return nil, errors.New("a nested repository may hold changes outside the snapshot")
	}
	if filtered, err := b.Git.Filtered(ctx, w.Path); err != nil || filtered {
		return nil, errors.New("the checkout's content filters prevent a reliable snapshot")
	}
	snap, err := b.Git.SnapshotCheckout(ctx, w.Path)
	if err != nil {
		return nil, err
	}
	staged, err := b.Git.IndexTree(ctx, w.Path, snap.HeadTree)
	if err != nil {
		return nil, err
	}

	// If settlement was interrupted after update-ref, the live index is
	// still the worker's original index. Recognize that version on retry.
	title := "Preserve work from Clawdline task " + r.ID
	marker := title + "\n\nStaged tree: " + staged
	message, err := b.Git.CommitMessage(ctx, w.Repository, snap.Head)
	if err != nil {
		return nil, err
	}
	saved := &WorkPreservation{Branch: w.Branch, Base: snap.Head}
	if !snap.Dirty() && strings.TrimSpace(message) == marker && entry.Branch == "refs/heads/"+w.Branch {
		saved.Base, saved.Commit = "", snap.Head
		return saved, nil
	}
	if !snap.Dirty() && staged == snap.HeadTree {
		return nil, nil
	}
	check, err := b.Git.SnapshotCheckout(ctx, w.Path)
	if err != nil {
		return nil, err
	}
	checkStaged, err := b.Git.IndexTree(ctx, w.Path, check.HeadTree)
	if err != nil {
		return nil, err
	}
	if check != snap || checkStaged != staged {
		return nil, errors.New("the checkout changed during preservation")
	}

	if entry.Branch == "refs/heads/"+w.Branch && !entry.Locked {
		base := snap.Head
		if staged != snap.HeadTree && staged != snap.Tree {
			base, err = b.Git.CommitTree(ctx, w.Repository, staged, base, title+" (staged version)")
		}
		if err == nil {
			var tip string
			tip, err = b.Git.CommitTree(ctx, w.Repository, snap.Tree, base, marker)
			if err == nil {
				err = b.Git.AdvanceBranch(ctx, w.Repository, w.Branch, snap.Head, tip)
				if err == nil {
					saved.Base, saved.Commit = "", tip
					return saved, nil
				}
			}
		}
	}
	return b.saveWorkerPatches(ctx, r, snap, staged, saved)
}

func (b *Broker) saveWorkerPatches(ctx context.Context, r Record, snap git.Snapshot, staged string, saved *WorkPreservation) (*WorkPreservation, error) {
	parent := filepath.Join(b.ReclaimedDir(), r.ID)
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
		patch, err := b.Git.BinaryDiff(ctx, repo, snap.Head, tree)
		if err != nil {
			return "", err
		}
		proved, err := b.Git.ApplyToTree(ctx, repo, snap.Head, patch)
		if err != nil || proved != tree {
			return "", errors.New("the recovery patch could not reproduce its snapshot")
		}
		return filepath.Join(dir, name), writeFileSync(filepath.Join(tmp, name), patch)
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

func workPreservationRefusal(err error) error {
	return refuseRaw(http.StatusConflict, "work_preservation_unavailable",
		fmt.Sprintf("The worker's changes could not be saved (%s). The task is still open. / 工作變更暫時無法保存，任務仍保持開啟。", err))
}

func logWorkerPreservationFailure(id string, err error) {
	var refusal Refusal
	if errors.As(err, &refusal) && refusal.Code == "work_preservation_unavailable" {
		log.Printf("orchestrator: task %s: %v", id, err)
	}
}
