package orchestrator

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/resourcefs"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// RootAssignmentCacheRetentionSecondsLimit is how long a private go-cache
// directory inside <state>/root-assignments/<id>/ stays after last modification
// before background sweep reclaims it: 7 days.
const RootAssignmentCacheRetentionSecondsLimit = 7 * 24 * 60 * 60

const (
	ReclaimRootAssignmentCache = "root_assignment_cache"
	WhyRootAssignmentCacheIdle = "root_assignment_go_cache_expired"
)

// reclaimRootAssignmentCaches removes aged, idle Go build cache directories
// (<state>/root-assignments/<id>/go-cache) once they are proven to carry Go's
// build cache README marker, contain no symlinks or nested .git directories,
// have no active process using the assignment or cache, and exceed
// RootAssignmentCacheRetentionSecondsLimit. It never removes artifacts/,
// ASSIGNMENT.md, or the parent assignment directory.
func (b *Broker) reclaimRootAssignmentCaches(ctx context.Context, rep *ReclaimReport, dryRun bool) {
	if b.Tasks.Dir == "" {
		return
	}
	raDir := filepath.Join(filepath.Dir(b.Tasks.Dir), "root-assignments")
	st, err := os.Lstat(raDir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return
	}
	raRoot, err := os.OpenRoot(raDir)
	if err != nil {
		return
	}
	defer raRoot.Close()

	dirFile, err := raRoot.Open(".")
	if err != nil {
		return
	}
	entries, err := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if err != nil {
		return
	}

	retention := time.Duration(RootAssignmentCacheRetentionSecondsLimit) * time.Second
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		id := entry.Name()
		if id == "" || strings.HasPrefix(id, ".") || filepath.Base(id) != id {
			continue
		}
		assignInfo, err := raRoot.Lstat(id)
		if err != nil || !assignInfo.IsDir() || assignInfo.Mode()&os.ModeSymlink != 0 {
			continue
		}
		cacheRel := filepath.Join(id, "go-cache")
		cacheInfo, err := raRoot.Lstat(cacheRel)
		if err != nil || !cacheInfo.IsDir() || cacheInfo.Mode()&os.ModeSymlink != 0 {
			continue
		}
		assignPath := filepath.Join(raDir, id)
		cachePath := filepath.Join(assignPath, "go-cache")

		newest, ok := verifySafeGoBuildCache(ctx, cachePath, cacheInfo.ModTime())
		if !ok {
			continue
		}
		if rep.At.Sub(newest) < retention {
			continue
		}
		if b.resourceUsePresence(ctx, assignPath) != "absent" || b.resourceUsePresence(ctx, cachePath) != "absent" {
			continue
		}
		d := ReclaimDecision{
			Task:    "root-assignment:" + id,
			Subject: ReclaimRootAssignmentCache,
			Path:    cachePath,
			Reason:  WhyRootAssignmentCacheIdle,
		}
		if dryRun {
			d.Outcome = ReclaimWouldRemove
			rep.Decisions = append(rep.Decisions, d)
			continue
		}
		// Re-verify go-cache marker, age, and process absence right before removal.
		newestAfter, okAfter := verifySafeGoBuildCache(ctx, cachePath, cacheInfo.ModTime())
		if !okAfter || rep.At.Sub(newestAfter) < retention {
			continue
		}
		if b.resourceUsePresence(ctx, assignPath) != "absent" || b.resourceUsePresence(ctx, cachePath) != "absent" {
			continue
		}
		if err := resourcefs.RemoveLegacyScratchRooted(assignPath, "go-cache"); err != nil {
			continue
		}
		d.Outcome = ReclaimRemoved
		rep.Removed++
		rep.Decisions = append(rep.Decisions, d)
	}
}

// verifySafeGoBuildCache confirms via os.OpenRoot that dir contains Go's
// "Go build cache" README marker, has no symlinks and no nested .git entries
// within the scan cap, and returns the newest observed mtime.
func verifySafeGoBuildCache(ctx context.Context, dir string, dirMod time.Time) (time.Time, bool) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return time.Time{}, false
	}
	defer root.Close()

	readmeInfo, err := root.Lstat("README")
	if err != nil || !readmeInfo.Mode().IsRegular() {
		return time.Time{}, false
	}
	rf, err := root.Open("README")
	if err != nil {
		return time.Time{}, false
	}
	readmeBytes, readErr := io.ReadAll(io.LimitReader(rf, 4096))
	_ = rf.Close()
	if readErr != nil || !bytes.Contains(readmeBytes, []byte("Go build cache")) {
		return time.Time{}, false
	}

	newest := dirMod
	if readmeInfo.ModTime().After(newest) {
		newest = readmeInfo.ModTime()
	}
	seen := 0
	var walkErr error
	walkErr = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		seen++
		if seen > taskresource.FilesLimit {
			return errors.New("scan limit exceeded")
		}
		if d.Type()&fs.ModeSymlink != 0 || d.Name() == ".git" {
			return errors.New("unsafe entry in go-cache")
		}
		info, ierr := root.Lstat(filepath.FromSlash(p))
		if ierr != nil || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("unreadable or symlinked entry")
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	if walkErr != nil {
		return time.Time{}, false
	}
	return newest, true
}
