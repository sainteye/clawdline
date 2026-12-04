package resourcefs

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

var goCacheEntry = regexp.MustCompile(`^go-build/[0-9a-f]{2}/[0-9a-f]{64}-[ad]$`)
var goBuildBucket = regexp.MustCompile(`^[0-9a-f]{2}$`)
var goBuildEntry = regexp.MustCompile(`^[0-9a-f]{64}-[ad]$`)
var goModuleVersion = regexp.MustCompile(`^[^@]+@v[0-9]`)

// SharedGoBuildMeasurement reports read-only Lstat accounting for a managed
// shared_go go-build directory without computing a whole-tree digest.
type SharedGoBuildMeasurement struct {
	Snapshot   Snapshot
	LowerBound bool
	Unknown    int64
}

// SharedGoTrimReport reports what an online shared_go go-build trim removed
// and skipped. It never removes go-mod or follows links.
type SharedGoTrimReport struct {
	Removed        Snapshot
	RemovedFiles   int64
	SkippedFiles   int64
	ProtectedFiles int64
	UnknownFiles   int64
	LowerBound     bool
}

type onlineGoEntry struct {
	relPath string
	info    os.FileInfo
	size    Snapshot
}

// MeasureSharedGoBuild counts files under go-build via Lstat up to maxFiles
// (defaulting to SharedGoBuildScanFilesLimit). Exceeding maxFiles sets
// LowerBound=true and returns the measured bytes so far rather than failing.
func (r *Root) MeasureSharedGoBuild(ctx context.Context, resource taskresource.Resource, maxFiles int64) (SharedGoBuildMeasurement, error) {
	if resource.Owner.Kind != "shared_go" || resource.Class != taskresource.Cache {
		return SharedGoBuildMeasurement{}, ErrUnsafe
	}
	dir, err := r.verified(resource)
	if err != nil {
		return SharedGoBuildMeasurement{}, err
	}
	defer dir.Close()
	m, _, err := scanSharedGoBuild(ctx, dir, maxFiles, false)
	return m, err
}

// TrimSharedGoBuildOnline trims recognized regular files (`xx/<64-hex>-[ad]`)
// inside a managed shared_go go-build directory while consumers may still be
// active. Entries used within protect (typically 2 hours) stay untouched;
// concurrent changes to individual entries are skipped rather than aborting
// the batch. go-mod is never touched by this path.
func (r *Root) TrimSharedGoBuildOnline(
	ctx context.Context,
	resource taskresource.Resource,
	budget int64,
	protect time.Duration,
	now time.Time,
	maxFiles int64,
	authorize func() (bool, error),
) (SharedGoTrimReport, error) {
	if resource.Owner.Kind != "shared_go" || resource.Class != taskresource.Cache || budget < 0 || protect < 0 || authorize == nil {
		return SharedGoTrimReport{}, ErrUnsafe
	}
	dir, err := r.verified(resource)
	if err != nil {
		return SharedGoTrimReport{}, err
	}
	defer dir.Close()
	m, entries, err := scanSharedGoBuild(ctx, dir, maxFiles, true)
	if err != nil {
		return SharedGoTrimReport{}, err
	}
	rep := SharedGoTrimReport{
		Removed:      Snapshot{AllocationKnown: true},
		UnknownFiles: m.Unknown,
		LowerBound:   m.LowerBound,
	}
	used := m.Snapshot.Logical
	if m.Snapshot.AllocationKnown {
		used = m.Snapshot.Allocated
	}
	if used <= budget {
		if m.LowerBound {
			return rep, ErrInventoryIncomplete
		}
		return rep, nil
	}
	buildDir, rootInfo, err := openSharedGoBuildDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return rep, nil
		}
		return rep, err
	}
	defer buildDir.Close()

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].info.ModTime().Equal(entries[j].info.ModTime()) {
			return entries[i].relPath < entries[j].relPath
		}
		return entries[i].info.ModTime().Before(entries[j].info.ModTime())
	})
	cutoff := now.Add(-protect)
	authorizeOnce := func() (bool, error) {
		if authorize == nil {
			return true, nil
		}
		allowed, err := authorize()
		authorize = nil
		return allowed, err
	}
	for _, entry := range entries {
		if used <= budget {
			break
		}
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		if !entry.info.ModTime().Before(cutoff) {
			rep.ProtectedFiles++
			continue
		}
		entrySize := entry.size.Logical
		if m.Snapshot.AllocationKnown {
			entrySize = entry.size.Allocated
		}
		ok, err := verifyOnlineGoEntry(buildDir, rootInfo, entry, cutoff, &rep, &used, entrySize)
		if err != nil {
			return rep, err
		}
		if !ok {
			continue
		}
		wasPendingAuth := authorize != nil
		if allowed, err := authorizeOnce(); err != nil || !allowed {
			return rep, err
		}
		if wasPendingAuth {
			if err := ctx.Err(); err != nil {
				return rep, err
			}
			// Re-verify the first candidate after durable intent writing so an
			// entry refreshed or replaced during authorize is never unlinked.
			ok, err = verifyOnlineGoEntry(buildDir, rootInfo, entry, cutoff, &rep, &used, entrySize)
			if err != nil {
				return rep, err
			}
			if !ok {
				continue
			}
		}
		if err := r.current(); err != nil {
			return rep, err
		}
		if err := buildDir.Remove(entry.relPath); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				rep.SkippedFiles++
				used -= entrySize
				continue
			}
			return rep, err
		}
		rep.RemovedFiles++
		rep.Removed.Logical += entry.size.Logical
		rep.Removed.Allocated += entry.size.Allocated
		rep.Removed.AllocationKnown = rep.Removed.AllocationKnown && entry.size.AllocationKnown
		used -= entrySize
	}
	return rep, nil
}

func verifyOnlineGoEntry(
	buildDir *os.Root,
	rootInfo os.FileInfo,
	entry onlineGoEntry,
	cutoff time.Time,
	rep *SharedGoTrimReport,
	used *int64,
	entrySize int64,
) (bool, error) {
	currentInfo, err := buildDir.Lstat(entry.relPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			rep.SkippedFiles++
			*used -= entrySize
			return false, nil
		}
		return false, err
	}
	if !currentInfo.Mode().IsRegular() || !sameFilesystem(rootInfo, currentInfo) {
		rep.UnknownFiles++
		return false, nil
	}
	if !currentInfo.ModTime().Before(cutoff) {
		rep.ProtectedFiles++
		return false, nil
	}
	if !os.SameFile(entry.info, currentInfo) || entry.info.Size() != currentInfo.Size() || !entry.info.ModTime().Equal(currentInfo.ModTime()) {
		rep.SkippedFiles++
		return false, nil
	}
	return true, nil
}

func openSharedGoBuildDir(dir *os.Root) (*os.Root, os.FileInfo, error) {
	base, err := dir.Stat(".")
	if err != nil {
		return nil, nil, err
	}
	st, err := dir.Lstat("go-build")
	if err != nil {
		return nil, nil, err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || !sameFilesystem(base, st) {
		return nil, nil, ErrUnsafe
	}
	buildDir, err := dir.OpenRoot("go-build")
	if err != nil {
		return nil, nil, err
	}
	opened, err := buildDir.Stat(".")
	if err != nil || !os.SameFile(st, opened) || !sameFilesystem(base, opened) {
		buildDir.Close()
		return nil, nil, ErrChanged
	}
	return buildDir, opened, nil
}

func scanSharedGoBuild(ctx context.Context, dir *os.Root, maxFiles int64, collect bool) (SharedGoBuildMeasurement, []onlineGoEntry, error) {
	if maxFiles <= 0 {
		maxFiles = taskresource.SharedGoBuildScanFilesLimit
	}
	out := SharedGoBuildMeasurement{
		Snapshot: Snapshot{Measured: true, AllocationKnown: true},
	}
	buildDir, rootInfo, err := openSharedGoBuildDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil, nil
		}
		return SharedGoBuildMeasurement{}, nil, err
	}
	defer buildDir.Close()

	topFile, err := buildDir.Open(".")
	if err != nil {
		return SharedGoBuildMeasurement{}, nil, err
	}
	topEntries, err := topFile.ReadDir(-1)
	topFile.Close()
	if err != nil {
		return SharedGoBuildMeasurement{}, nil, err
	}
	sort.Slice(topEntries, func(i, j int) bool { return topEntries[i].Name() < topEntries[j].Name() })

	var candidates []onlineGoEntry
	var scanned int64
	addFile := func(st os.FileInfo) error {
		n := st.Size()
		a, known := allocatedBytes(st)
		if n < 0 || a < 0 || out.Snapshot.Logical > math.MaxInt64-n || out.Snapshot.Allocated > math.MaxInt64-a {
			return ErrUnsafe
		}
		out.Snapshot.Logical += n
		out.Snapshot.Allocated += a
		out.Snapshot.AllocationKnown = out.Snapshot.AllocationKnown && known
		return nil
	}

	for _, top := range topEntries {
		if err := ctx.Err(); err != nil {
			return SharedGoBuildMeasurement{}, nil, err
		}
		name := top.Name()
		st, err := buildDir.Lstat(name)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return SharedGoBuildMeasurement{}, nil, err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			out.Unknown++
			continue
		}
		if !sameFilesystem(rootInfo, st) {
			return SharedGoBuildMeasurement{}, nil, ErrUnsafe
		}
		if !st.IsDir() {
			if !st.Mode().IsRegular() {
				out.Unknown++
				continue
			}
			scanned++
			if scanned > maxFiles {
				out.LowerBound = true
				return out, candidates, nil
			}
			out.Snapshot.Files++
			if err := addFile(st); err != nil {
				return SharedGoBuildMeasurement{}, nil, err
			}
			continue
		}
		if !goBuildBucket.MatchString(name) {
			out.Unknown++
			continue
		}
		hitBound, err := scanSharedGoBuildBucket(ctx, buildDir, rootInfo, name, maxFiles, collect, &scanned, &out, &candidates, addFile)
		if err != nil {
			return SharedGoBuildMeasurement{}, nil, err
		}
		if hitBound {
			out.LowerBound = true
			return out, candidates, nil
		}
	}
	return out, candidates, nil
}

func scanSharedGoBuildBucket(
	ctx context.Context,
	buildDir *os.Root,
	rootInfo os.FileInfo,
	name string,
	maxFiles int64,
	collect bool,
	scanned *int64,
	out *SharedGoBuildMeasurement,
	candidates *[]onlineGoEntry,
	addFile func(os.FileInfo) error,
) (bool, error) {
	bucketFile, err := buildDir.Open(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	bucketEntries, err := bucketFile.ReadDir(-1)
	bucketFile.Close()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	for _, f := range bucketEntries {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		rel := name + "/" + f.Name()
		info, err := buildDir.Lstat(rel)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return false, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			if info.Mode()&os.ModeSymlink == 0 && !sameFilesystem(rootInfo, info) {
				return false, ErrUnsafe
			}
			out.Unknown++
			continue
		}
		if !sameFilesystem(rootInfo, info) {
			return false, ErrUnsafe
		}
		*scanned++
		if *scanned > maxFiles {
			return true, nil
		}
		out.Snapshot.Files++
		if err := addFile(info); err != nil {
			return false, err
		}
		if !goBuildEntry.MatchString(f.Name()) {
			out.Unknown++
			continue
		}
		if collect {
			a, known := allocatedBytes(info)
			*candidates = append(*candidates, onlineGoEntry{
				relPath: rel,
				info:    info,
				size:    Snapshot{Logical: info.Size(), Allocated: a, AllocationKnown: known},
			})
		}
	}
	return false, nil
}

func (r *Root) GoCachePath(resource taskresource.Resource) (string, error) {
	if resource.Owner.Kind != "shared_go" || resource.Class != taskresource.Cache {
		return "", ErrUnsafe
	}
	dir, err := r.verified(resource)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	for _, name := range []string{"go-build", "go-mod"} {
		if err := dir.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		info, err := dir.Lstat(name)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", ErrUnsafe
		}
	}
	return filepath.Join(r.path, resource.ID, "go-build"), nil
}

// TrimGoCache keeps the newest recognized Go entries inside the existing
// resource. The service fences new consumers and proves all old consumers gone
// before calling it. Only this resource's build entries and modules are eligible.
// authorize runs once, before the first candidate could be unlinked.
func (r *Root) TrimGoCache(ctx context.Context, resource taskresource.Resource, expected string, budget int64, authorize func() (bool, error)) (Snapshot, error) {
	if resource.Owner.Kind != "shared_go" || resource.Class != taskresource.Cache || expected == "" || budget < 0 || authorize == nil {
		return Snapshot{}, ErrUnsafe
	}
	before, err := r.Snapshot(ctx, resource)
	if err != nil {
		return Snapshot{}, err
	}
	if before.Digest != expected {
		return Snapshot{}, ErrChanged
	}
	used := before.Logical
	if before.AllocationKnown {
		used = before.Allocated
	}
	if used <= budget {
		return Snapshot{AllocationKnown: true}, nil
	}
	dir, err := r.verified(resource)
	if err != nil {
		return Snapshot{}, err
	}
	defer dir.Close()
	type candidate struct {
		path string
		info os.FileInfo
		size Snapshot
	}
	entries := []candidate{}
	err = fs.WalkDir(dir.FS(), "go-build", func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !goCacheEntry.MatchString(path) {
			return nil
		}
		info, err := dir.Lstat(path)
		if err != nil {
			return err
		}
		if e.IsDir() {
			child, err := dir.OpenRoot(path)
			if err != nil {
				return err
			}
			size, err := snapshot(ctx, child, false, true)
			child.Close()
			if err != nil {
				return err
			}
			entries = append(entries, candidate{path, info, size})
			return fs.SkipDir
		}
		a, known := allocatedBytes(info)
		entries = append(entries, candidate{path, info, Snapshot{Logical: info.Size(), Allocated: a, AllocationKnown: known}})
		return nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].info.ModTime().Equal(entries[j].info.ModTime()) {
			return entries[i].path < entries[j].path
		}
		return entries[i].info.ModTime().Before(entries[j].info.ModTime())
	})
	removed := Snapshot{AllocationKnown: true}
	authorizeOnce := func() (bool, error) {
		if authorize == nil {
			return true, nil
		}
		allowed, err := authorize()
		authorize = nil
		return allowed, err
	}
	for _, entry := range entries {
		if used <= budget {
			break
		}
		if allowed, err := authorizeOnce(); err != nil || !allowed {
			return removed, err
		}
		if ctx.Err() != nil {
			return removed, ctx.Err()
		}
		now, err := dir.Lstat(entry.path)
		if err != nil || !os.SameFile(entry.info, now) || entry.info.Size() != now.Size() || !entry.info.ModTime().Equal(now.ModTime()) {
			return removed, ErrChanged
		}
		if err := r.current(); err != nil {
			return removed, err
		}
		if err := dir.RemoveAll(entry.path); err != nil {
			return removed, err
		}
		removed.Logical += entry.size.Logical
		removed.Allocated += entry.size.Allocated
		removed.AllocationKnown = removed.AllocationKnown && entry.size.AllocationKnown
		n := entry.size.Logical
		if before.AllocationKnown {
			n = entry.size.Allocated
		}
		used -= n
	}
	if used > budget {
		modules, err := r.trimGoModules(ctx, dir, used-budget, before.AllocationKnown, authorizeOnce)
		removed.Logical += modules.Logical
		removed.Allocated += modules.Allocated
		removed.AllocationKnown = removed.AllocationKnown && modules.AllocationKnown
		return removed, err
	}
	return removed, nil
}

// Module trees are read-only by default. Open directories through the verified
// root before making them removable, and keep names Go does not own.
func (r *Root) trimGoModules(ctx context.Context, dir *os.Root, excess int64, allocated bool, authorize func() (bool, error)) (Snapshot, error) {
	removed := Snapshot{AllocationKnown: true}
	mod, err := dir.OpenRoot("go-mod")
	if errors.Is(err, fs.ErrNotExist) {
		return removed, nil // Resources created before the module cache was added.
	}
	if err != nil {
		return removed, err
	}
	defer mod.Close()
	err = fs.WalkDir(mod.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if excess <= 0 {
			return fs.SkipAll
		}
		if !entry.IsDir() || (path != "cache/download" && path != "cache/vcs" && !goModuleVersion.MatchString(entry.Name())) {
			return nil
		}
		child, err := mod.OpenRoot(path)
		if err != nil {
			return err
		}
		defer child.Close()
		identity, err := child.Stat(".")
		if err != nil {
			return err
		}
		bytes, err := snapshot(ctx, child, false, true)
		if err != nil {
			return err
		}
		if allowed, err := authorize(); err != nil {
			return err
		} else if !allowed {
			return fs.SkipAll
		}
		if err := r.current(); err != nil {
			return err
		}
		named, err := mod.Lstat(path)
		if err != nil || !os.SameFile(identity, named) {
			return ErrChanged
		}
		if err := fs.WalkDir(child.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if !entry.IsDir() {
				return nil
			}
			d, err := child.Open(path)
			if err != nil {
				return err
			}
			defer d.Close()
			return d.Chmod(0o700)
		}); err != nil {
			return err
		}
		if err := mod.RemoveAll(path); err != nil {
			return err
		}
		removed.Logical += bytes.Logical
		removed.Allocated += bytes.Allocated
		removed.AllocationKnown = removed.AllocationKnown && bytes.AllocationKnown
		if allocated {
			excess -= bytes.Allocated
		} else {
			excess -= bytes.Logical
		}
		return fs.SkipDir
	})
	return removed, err
}
