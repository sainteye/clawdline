package resourcefs

import (
	"context"
	"io/fs"
	"math"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// LegacySize is read-only accounting, never adoption or a deletion grant.
// Its caller must supply an authoritative legacy boundary. Links are counted
// by their own metadata and never followed to include a different owner.
func LegacySize(ctx context.Context, path string) (int64, error) {
	return measureTree(ctx, path, taskresource.FilesLimit)
}

// DevStorageSize returns bytes observed before an incomplete scan as well as
// the error. The caller may report that lower bound, never infer an exact total.
func DevStorageSize(ctx context.Context, path string) (int64, error) {
	return measureTree(ctx, path, taskresource.DiskSourceScanFilesLimit)
}

func measureTree(ctx context.Context, path string, maxEntries int) (int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return 0, ErrUnsafe
	}
	if !info.IsDir() {
		return measuredSize(info)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		return 0, ErrChanged
	}
	var total int64
	count := 0
	err = fs.WalkDir(root.FS(), ".", func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		count++
		if count > maxEntries {
			return ErrInventoryIncomplete
		}
		info, err := root.Lstat(path)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		n, err := measuredSize(info)
		if err != nil {
			return err
		}
		if total > math.MaxInt64-n {
			return ErrUnsafe
		}
		total += n
		return nil
	})
	return total, err
}
func measuredSize(info os.FileInfo) (int64, error) {
	n := info.Size()
	if allocated, known := allocatedBytes(info); known {
		n = allocated
	}
	if n < 0 {
		return 0, ErrUnsafe
	}
	return n, nil
}

// InspectLegacyScratch is a read-only rooted check after the broker's legacy
// ownership proof. It grants no generic path-based removal authority.
func InspectLegacyScratch(ctx context.Context, path string) (Snapshot, error) {
	return inspectLegacy(ctx, path, true)
}

func InspectLegacyArtifacts(ctx context.Context, path string) (Snapshot, error) {
	return inspectLegacy(ctx, path, false)
}

func inspectLegacy(ctx context.Context, path string, scratch bool) (Snapshot, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return Snapshot{}, ErrUnsafe
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return Snapshot{}, err
	}
	defer root.Close()
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		return Snapshot{}, ErrChanged
	}
	return snapshotWithOptions(ctx, root, false, true, scratch, !scratch, nil)
}

func isGitBoundaryName(name string) bool {
	// Windows and default macOS volumes treat case variants as the same path.
	return strings.EqualFold(strings.TrimRight(name, " ."), ".git")
}

func hasBareGitLayout(root *os.Root, directory string) bool {
	// Git repositories may have no .git entry (including bare package caches).
	// Treat the layout itself as evidence to keep, without invoking Git or
	// trusting config, filters, object alternates, or remote-tracking refs.
	for _, name := range [...]string{"HEAD", "objects"} {
		if _, err := root.Lstat(pathpkg.Join(directory, name)); os.IsNotExist(err) {
			return false
		}
	}
	return true
}

// verifyInternalNodeBinLink accepts only a relative leaf symlink under a
// node_modules/.bin/ directory whose cleaned target stays strictly inside the
// opened os.Root and resolves to an existing regular file on the same
// filesystem. Outside links, escaping .. links, dangling links, directory links,
// and chained symlinks are all rejected.
func verifyInternalNodeBinLink(root *os.Root, rootInfo os.FileInfo, relPath string) (string, bool) {
	if !isNodeModulesBinPath(relPath) {
		return "", false
	}
	target, err := root.Readlink(relPath)
	if err != nil || target == "" || strings.HasPrefix(target, "/") || filepath.IsAbs(target) {
		return "", false
	}
	cleanTarget := pathpkg.Clean(pathpkg.Join(pathpkg.Dir(relPath), target))
	if cleanTarget == "." || cleanTarget == ".." || strings.HasPrefix(cleanTarget, "../") {
		return "", false
	}
	targetInfo, err := root.Lstat(cleanTarget)
	if err != nil || !targetInfo.Mode().IsRegular() || !sameFilesystem(rootInfo, targetInfo) {
		return "", false
	}
	return target, true
}

func isNodeModulesBinPath(relPath string) bool {
	parts := strings.Split(relPath, "/")
	for i := 0; i+2 < len(parts); i++ {
		if parts[i] == "node_modules" && parts[i+1] == ".bin" && parts[i+2] != "" && i+2 == len(parts)-1 {
			return true
		}
	}
	return false
}
