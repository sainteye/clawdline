package resourcesvc

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	ReclaimRootWorktree = "root_worktree"
	WhyRootWorktreeIdle = "root_worktree_landed_clean"
)

type RootWorktreeOwnerRecord struct {
	Kind       string `json:"kind"`
	Repository string `json:"repository"`
	Path       string `json:"path"`
	Base       string `json:"base"`
	CreatedAt  int64  `json:"created_at"`
}

// ReclaimRootWorktrees sweeps <state>/root-worktrees/ using the same positive
// proof as tools/check-worktrees.sh: matching owner.json, registered clean
// unlocked checkout, HEAD on main, idle (no open process inside), and age beyond
// the retention policy. Uses non-force git worktree remove.
func (s *Service) ReclaimRootWorktrees(ctx context.Context, rep *ReclaimReport, retention time.Duration, dryRun bool) {
	if s.Git == nil || TaskRoot(s.Tasks) == "" {
		return
	}
	rootDir := filepath.Join(filepath.Dir(TaskRoot(s.Tasks)), "root-worktrees")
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
		headSHA, ok := s.rootWorktreeLandedClean(ctx, rec.Repository, resolvedCheckout)
		if !ok {
			continue
		}
		if s.UsePresence(ctx, resolvedCheckout) != "absent" {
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
		headAfter, okAfter := s.rootWorktreeLandedClean(ctx, rec.Repository, resolvedCheckout)
		if !okAfter || headAfter != headSHA {
			continue
		}
		if err := s.Git.RemoveCleanWorktree(ctx, rec.Repository, resolvedCheckout); err != nil {
			continue
		}
		_ = rootFS.Remove(recName)
		d.Outcome = ReclaimRemoved
		rep.Removed++
		rep.Decisions = append(rep.Decisions, d)
	}
}

func (s *Service) rootWorktreeLandedClean(ctx context.Context, repo, checkout string) (string, bool) {
	wts, err := s.Git.Worktrees(ctx, repo)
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
	filtered, err := s.Git.Filtered(ctx, checkout)
	if err != nil || filtered {
		return "", false
	}
	clean, known := s.Git.CleanForClose(ctx, checkout)
	if !known || !clean {
		return "", false
	}
	snap, err := s.Git.SnapshotCheckout(ctx, checkout)
	if err != nil || snap.Dirty() || snap.Head == "" {
		return "", false
	}
	targetRef := "refs/heads/main"
	if _, err := s.Git.RefCommit(ctx, repo, targetRef); err != nil {
		targetRef = "refs/heads/master"
		if _, err := s.Git.RefCommit(ctx, repo, targetRef); err != nil {
			return "", false
		}
	}
	anc, err := s.Git.IsAncestor(ctx, repo, snap.Head, targetRef)
	if err != nil || !anc {
		return "", false
	}
	return snap.Head, true
}

func readRootWorktreeOwner(rootFS *os.Root, recName string) (RootWorktreeOwnerRecord, bool) {
	st, err := rootFS.Lstat(recName)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 16<<10 {
		return RootWorktreeOwnerRecord{}, false
	}
	f, err := rootFS.Open(recName)
	if err != nil {
		return RootWorktreeOwnerRecord{}, false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return RootWorktreeOwnerRecord{}, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, 16<<10+1))
	if err != nil || len(raw) > 16<<10 {
		return RootWorktreeOwnerRecord{}, false
	}
	var rec RootWorktreeOwnerRecord
	if json.Unmarshal(raw, &rec) != nil {
		return RootWorktreeOwnerRecord{}, false
	}
	return rec, true
}
