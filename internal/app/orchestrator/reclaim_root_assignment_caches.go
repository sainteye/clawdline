package orchestrator

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// RootAssignmentCacheRetentionSecondsLimit is how long a private go-cache
// directory inside <state>/root-assignments/<id>/ stays after last activity
// before background sweep reclaims it: 7 days.
const RootAssignmentCacheRetentionSecondsLimit = 7 * 24 * 60 * 60

const (
	ReclaimRootAssignmentCache = "root_assignment_cache"
	WhyRootAssignmentCacheIdle = "root_assignment_go_cache_expired"
)

// goBuildCacheMarker is the exact opening sentence Go's toolchain writes to
// GOCACHE/README (matching internal/adapters/gocache.Recognized).
const goBuildCacheMarker = "This directory holds cached build artifacts from the Go build system."

type verifiedGoCachePlan struct {
	bytes     int64
	newest    time.Time
	files     []string // relative slash paths inside cacheRoot
	shardDirs []string // 2-hex shard dirs inside cacheRoot
}

// reclaimRootAssignmentCaches removes aged, idle Go build cache directories
// (<state>/root-assignments/<id>/go-cache) using a single pinned os.Root
// hierarchy. It requires Go's genuine build-cache README marker (SameFile
// verified), strict Go cache layout (only README, trim.txt, and 00-ff shards
// holding regular <64-hex>-[ad] files), no active process in the assignment,
// and both cache and parent assignment activity older than
// RootAssignmentCacheRetentionSecondsLimit. Unrecognized files abort removal
// rather than calling RemoveAll, and artifacts/ / ASSIGNMENT.md are never touched.
func (b *Broker) reclaimRootAssignmentCaches(ctx context.Context, rep *ReclaimReport, dryRun bool) {
	if taskRoot(b.Tasks) == "" {
		return
	}
	raDir := filepath.Join(filepath.Dir(taskRoot(b.Tasks)), "root-assignments")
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
		assignRoot, err := raRoot.OpenRoot(id)
		if err != nil {
			continue
		}
		b.reclaimOneRootAssignmentCache(ctx, rep, raDir, id, assignInfo, assignRoot, retention, dryRun)
		_ = assignRoot.Close()
	}
}

func (b *Broker) reclaimOneRootAssignmentCache(
	ctx context.Context,
	rep *ReclaimReport,
	raDir, id string,
	assignInfo fs.FileInfo,
	assignRoot *os.Root,
	retention time.Duration,
	dryRun bool,
) {
	cacheInfo, err := assignRoot.Lstat("go-cache")
	if err != nil {
		return
	}
	assignPath := filepath.Join(raDir, id)
	cachePath := filepath.Join(assignPath, "go-cache")
	recordKept := func(reason string) {
		rep.Kept++
		rep.Decisions = append(rep.Decisions, ReclaimDecision{
			Task:    "root-assignment:" + id,
			Subject: ReclaimRootAssignmentCache,
			Path:    cachePath,
			Outcome: ReclaimKept,
			Reason:  reason,
		})
	}
	if !cacheInfo.IsDir() || cacheInfo.Mode()&os.ModeSymlink != 0 {
		recordKept(WhyUnreadable)
		return
	}
	// Check parent assignment freshness before walking the cache tree.
	parentActivity := parentAssignmentActivity(assignRoot, assignInfo.ModTime())
	if rep.At.Sub(parentActivity) < retention {
		recordKept(WhyGrace)
		return
	}

	cacheRoot, err := assignRoot.OpenRoot("go-cache")
	if err != nil {
		recordKept(WhyUnreadable)
		return
	}
	defer cacheRoot.Close()

	openedDot, err := cacheRoot.Lstat(".")
	if err != nil || !os.SameFile(cacheInfo, openedDot) {
		recordKept(WhyChanged)
		return
	}

	plan, ok := inspectStrictGoBuildCache(ctx, cacheRoot, cacheInfo.ModTime())
	if !ok {
		recordKept(WhyUnreadable)
		return
	}
	newest := plan.newest
	if parentActivity.After(newest) {
		newest = parentActivity
	}
	if rep.At.Sub(newest) < retention {
		recordKept(WhyGrace)
		return
	}

	switch presence := b.resourceUsePresence(ctx, assignPath); presence {
	case "absent":
	case "present":
		recordKept(WhyOwnerPresent)
		return
	default:
		recordKept(WhyOwnerUnknown)
		return
	}

	d := ReclaimDecision{
		Task:    "root-assignment:" + id,
		Subject: ReclaimRootAssignmentCache,
		Path:    cachePath,
		Reason:  WhyRootAssignmentCacheIdle,
		Bytes:   plan.bytes,
	}
	if dryRun {
		d.Outcome = ReclaimWouldRemove
		rep.Removed++
		rep.BytesFreed += plan.bytes
		rep.Decisions = append(rep.Decisions, d)
		return
	}

	// Re-verify process absence, parent activity, and cache root identity right
	// before unlinking only the verified Go cache entries through cacheRoot.
	if b.resourceUsePresence(ctx, assignPath) != "absent" {
		recordKept(WhyOwnerPresent)
		return
	}
	if rep.At.Sub(parentAssignmentActivity(assignRoot, assignInfo.ModTime())) < retention {
		recordKept(WhyGrace)
		return
	}
	currentCacheInfo, err := assignRoot.Lstat("go-cache")
	if err != nil || !os.SameFile(cacheInfo, currentCacheInfo) {
		recordKept(WhyChanged)
		return
	}
	if err := removeVerifiedGoCacheEntries(cacheRoot, plan); err != nil {
		recordKept(WhyRemoveFailed)
		return
	}
	_ = cacheRoot.Close()
	finalCacheInfo, err := assignRoot.Lstat("go-cache")
	if err != nil || !os.SameFile(cacheInfo, finalCacheInfo) {
		recordKept(WhyChanged)
		return
	}
	// assignRoot.Remove succeeds only if go-cache is now empty; any concurrently
	// created foreign file leaves the directory intact instead of deleting it.
	if err := assignRoot.Remove("go-cache"); err != nil && !errors.Is(err, os.ErrNotExist) {
		recordKept(WhyRemoveFailed)
		return
	}
	d.Outcome = ReclaimRemoved
	rep.Removed++
	rep.BytesFreed += plan.bytes
	rep.Decisions = append(rep.Decisions, d)
}

func parentAssignmentActivity(assignRoot *os.Root, dirMod time.Time) time.Time {
	newest := dirMod
	for _, name := range []string{"ASSIGNMENT.md", "artifacts"} {
		if st, err := assignRoot.Lstat(name); err == nil && st.ModTime().After(newest) {
			newest = st.ModTime()
		}
	}
	return newest
}

// inspectStrictGoBuildCache verifies via cacheRoot that the directory begins
// with Go's exact README marker (SameFile checked) and contains exclusively
// recognized Go build cache entries (README, trim.txt, and 00-ff shards holding
// regular <64-hex>-[ad] files) within SharedGoBuildScanFilesLimit.
func inspectStrictGoBuildCache(ctx context.Context, cacheRoot *os.Root, dirMod time.Time) (verifiedGoCachePlan, bool) {
	readmeInfo, err := cacheRoot.Lstat("README")
	if err != nil || !readmeInfo.Mode().IsRegular() {
		return verifiedGoCachePlan{}, false
	}
	rf, err := cacheRoot.Open("README")
	if err != nil {
		return verifiedGoCachePlan{}, false
	}
	fstat, statErr := rf.Stat()
	if statErr != nil || !fstat.Mode().IsRegular() || !os.SameFile(readmeInfo, fstat) {
		_ = rf.Close()
		return verifiedGoCachePlan{}, false
	}
	buf := make([]byte, len(goBuildCacheMarker))
	_, readErr := io.ReadFull(rf, buf)
	_ = rf.Close()
	if readErr != nil || string(buf) != goBuildCacheMarker {
		return verifiedGoCachePlan{}, false
	}

	plan := verifiedGoCachePlan{newest: dirMod}
	if readmeInfo.ModTime().After(plan.newest) {
		plan.newest = readmeInfo.ModTime()
	}

	topDir, err := cacheRoot.Open(".")
	if err != nil {
		return verifiedGoCachePlan{}, false
	}
	topEntries, err := topDir.ReadDir(-1)
	_ = topDir.Close()
	if err != nil {
		return verifiedGoCachePlan{}, false
	}

	seen := 0
	for _, te := range topEntries {
		if ctx.Err() != nil {
			return verifiedGoCachePlan{}, false
		}
		name := te.Name()
		seen++
		if seen > taskresource.SharedGoBuildScanFilesLimit {
			return verifiedGoCachePlan{}, false
		}
		if strings.EqualFold(name, ".git") || te.Type()&fs.ModeSymlink != 0 {
			return verifiedGoCachePlan{}, false
		}
		info, ierr := cacheRoot.Lstat(name)
		if ierr != nil || info.Mode()&os.ModeSymlink != 0 {
			return verifiedGoCachePlan{}, false
		}
		if info.ModTime().After(plan.newest) {
			plan.newest = info.ModTime()
		}
		if name == "README" || name == "trim.txt" {
			if !info.Mode().IsRegular() {
				return verifiedGoCachePlan{}, false
			}
			if info.Size() > 0 {
				plan.bytes += info.Size()
			}
			plan.files = append(plan.files, name)
			continue
		}
		if !isTwoLowerHex(name) || !info.IsDir() {
			return verifiedGoCachePlan{}, false
		}
		shardFile, oerr := cacheRoot.Open(name)
		if oerr != nil {
			return verifiedGoCachePlan{}, false
		}
		shardEntries, rerr := shardFile.ReadDir(-1)
		_ = shardFile.Close()
		if rerr != nil {
			return verifiedGoCachePlan{}, false
		}
		for _, se := range shardEntries {
			if ctx.Err() != nil {
				return verifiedGoCachePlan{}, false
			}
			sname := se.Name()
			seen++
			if seen > taskresource.SharedGoBuildScanFilesLimit {
				return verifiedGoCachePlan{}, false
			}
			if !isGoCacheEntryFile(sname) || se.Type()&fs.ModeSymlink != 0 {
				return verifiedGoCachePlan{}, false
			}
			rel := filepath.Join(name, sname)
			sinfo, sierr := cacheRoot.Lstat(rel)
			if sierr != nil || !sinfo.Mode().IsRegular() {
				return verifiedGoCachePlan{}, false
			}
			if sinfo.ModTime().After(plan.newest) {
				plan.newest = sinfo.ModTime()
			}
			if sinfo.Size() > 0 {
				plan.bytes += sinfo.Size()
			}
			plan.files = append(plan.files, rel)
		}
		plan.shardDirs = append(plan.shardDirs, name)
	}
	return plan, true
}

func removeVerifiedGoCacheEntries(cacheRoot *os.Root, plan verifiedGoCachePlan) error {
	for _, rel := range plan.files {
		info, err := cacheRoot.Lstat(rel)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("cache entry changed to non-regular file")
		}
		if err := cacheRoot.Remove(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, shard := range plan.shardDirs {
		if err := cacheRoot.Remove(shard); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func isTwoLowerHex(s string) bool {
	if len(s) != 2 {
		return false
	}
	return isLowerHexByte(s[0]) && isLowerHexByte(s[1])
}

func isGoCacheEntryFile(name string) bool {
	if len(name) != 66 || name[64] != '-' || (name[65] != 'a' && name[65] != 'd') {
		return false
	}
	for i := 0; i < 64; i++ {
		if !isLowerHexByte(name[i]) {
			return false
		}
	}
	return true
}

func isLowerHexByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
}
