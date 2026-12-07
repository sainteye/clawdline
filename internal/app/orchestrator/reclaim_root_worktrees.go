package orchestrator

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RootWorktreeRetentionSecondsLimit is how long a clean, landed, idle Root
// checkout under <state>/root-worktrees/ stays before periodic sweep removes
// it: 7 days.
const RootWorktreeRetentionSecondsLimit = 7 * 24 * 60 * 60

const (
	ReclaimRootWorktree = "root_worktree"
	WhyRootWorktreeIdle = "root_worktree_landed_clean"
)

type rootWorktreeOwnerRecord struct {
	Kind       string `json:"kind"`
	Repository string `json:"repository"`
	Path       string `json:"path"`
	Base       string `json:"base"`
	CreatedAt  int64  `json:"created_at"`
}

// reclaimRootWorktrees sweeps <state>/root-worktrees/ using the same positive
// proof as tools/check-worktrees.sh: matching owner.json, registered clean
// unlocked checkout, HEAD on main, idle (no open process inside), and at least
// RootWorktreeRetentionSecondsLimit old. Uses non-force git worktree remove.
func (b *Broker) reclaimRootWorktrees(ctx context.Context, rep *ReclaimReport, dryRun bool) {
	if b.Git == nil || taskRoot(b.Tasks) == "" {
		return
	}
	rootDir := filepath.Join(filepath.Dir(taskRoot(b.Tasks)), "root-worktrees")
	st, err := os.Lstat(rootDir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return
	}
	rootFS, err := os.OpenRoot(rootDir)
	if err != nil {
		return
	}
	defer rootFS.Close()
	dirFile, err := rootFS.Open(".")
	if err != nil {
		return
	}
	entries, err := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if err != nil {
		return
	}
	retention := time.Duration(RootWorktreeRetentionSecondsLimit) * time.Second
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		recName := entry.Name()
		if !strings.HasSuffix(recName, ".owner.json") {
			continue
		}
		name := strings.TrimSuffix(recName, ".owner.json")
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		rec, ok := readRootWorktreeOwner(rootFS, recName)
		if !ok || rec.Kind != "root_checkout" || rec.Repository == "" || rec.Path == "" || rec.CreatedAt <= 0 {
			continue
		}
		if rep.At.Sub(time.Unix(rec.CreatedAt, 0)) < retention {
			continue
		}
		wtInfo, err := rootFS.Lstat(name)
		if err != nil || !wtInfo.IsDir() || wtInfo.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if rep.At.Sub(wtInfo.ModTime()) < retention {
			continue
		}
		checkoutPath := filepath.Join(rootDir, name)
		resolvedCheckout, err := filepath.EvalSymlinks(checkoutPath)
		if err != nil || filepath.Clean(resolvedCheckout) != filepath.Clean(rec.Path) {
			continue
		}
		headSHA, ok := b.rootWorktreeLandedClean(ctx, rec.Repository, resolvedCheckout)
		if !ok {
			continue
		}
		if b.resourceUsePresence(ctx, resolvedCheckout) != "absent" {
			continue
		}
		d := ReclaimDecision{
			Task:    "root:" + name,
			Subject: ReclaimRootWorktree,
			Path:    resolvedCheckout,
			Reason:  WhyRootWorktreeIdle,
		}
		if dryRun {
			d.Outcome = ReclaimWouldRemove
			rep.Decisions = append(rep.Decisions, d)
			continue
		}
		// Re-verify HEAD and cleanliness after process scan before removing.
		headAfter, okAfter := b.rootWorktreeLandedClean(ctx, rec.Repository, resolvedCheckout)
		if !okAfter || headAfter != headSHA {
			continue
		}
		if err := b.Git.RemoveCleanWorktree(ctx, rec.Repository, resolvedCheckout); err != nil {
			continue
		}
		_ = rootFS.Remove(recName)
		d.Outcome = ReclaimRemoved
		rep.Removed++
		rep.Decisions = append(rep.Decisions, d)
	}
}

func (b *Broker) rootWorktreeLandedClean(ctx context.Context, repo, checkout string) (string, bool) {
	wts, err := b.Git.Worktrees(ctx, repo)
	if err != nil {
		return "", false
	}
	registered := false
	for _, wt := range wts {
		if wt.Locked || wt.Prunable {
			continue
		}
		resolvedWT, err := filepath.EvalSymlinks(wt.Path)
		if err == nil && filepath.Clean(resolvedWT) == filepath.Clean(checkout) {
			registered = true
			break
		}
	}
	if !registered {
		return "", false
	}
	filtered, err := b.Git.Filtered(ctx, checkout)
	if err != nil || filtered {
		return "", false
	}
	clean, known := b.Git.CleanForClose(ctx, checkout)
	if !known || !clean {
		return "", false
	}
	snap, err := b.Git.SnapshotCheckout(ctx, checkout)
	if err != nil || snap.Dirty() || snap.Head == "" {
		return "", false
	}
	targetRef := "refs/heads/main"
	if _, err := b.Git.RefCommit(ctx, repo, targetRef); err != nil {
		targetRef = "refs/heads/master"
		if _, err := b.Git.RefCommit(ctx, repo, targetRef); err != nil {
			return "", false
		}
	}
	anc, err := b.Git.IsAncestor(ctx, repo, snap.Head, targetRef)
	if err != nil || !anc {
		return "", false
	}
	return snap.Head, true
}

func readRootWorktreeOwner(rootFS *os.Root, recName string) (rootWorktreeOwnerRecord, bool) {
	st, err := rootFS.Lstat(recName)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 16<<10 {
		return rootWorktreeOwnerRecord{}, false
	}
	f, err := rootFS.Open(recName)
	if err != nil {
		return rootWorktreeOwnerRecord{}, false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return rootWorktreeOwnerRecord{}, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, 16<<10+1))
	if err != nil || len(raw) > 16<<10 {
		return rootWorktreeOwnerRecord{}, false
	}
	var rec rootWorktreeOwnerRecord
	if json.Unmarshal(raw, &rec) != nil {
		return rootWorktreeOwnerRecord{}, false
	}
	return rec, true
}
