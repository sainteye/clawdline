package orchestrator

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// StorageBreakdownCategorySecondsLimit is the per-category scan timeout so one
// huge directory (such as a large tasks/ tree) marks only its own bucket as a
// lower bound without starving the remaining storage categories.
const StorageBreakdownCategorySecondsLimit = 5

type storageCategorySpec struct {
	category  contract.MachineStorageCategory
	managedBy contract.MachineStorageManagedBy
	relPaths  []string
	countDirs []string
}

var storageBreakdownSpecs = []storageCategorySpec{
	{
		category:  contract.MachineStorageCategoryBuildCache,
		managedBy: contract.MachineStorageManagedByAutomatic,
		relPaths:  []string{"task-resources-v1"},
	},
	{
		category:  contract.MachineStorageCategoryTasksAndScratch,
		managedBy: contract.MachineStorageManagedByMixed,
		relPaths:  []string{"tasks", "root-assignments"},
		countDirs: []string{"tasks", "root-assignments"},
	},
	{
		category:  contract.MachineStorageCategoryWorktrees,
		managedBy: contract.MachineStorageManagedByMixed,
		relPaths:  []string{"worktrees", "root-worktrees"},
		countDirs: []string{"worktrees", "root-worktrees"},
	},
	{
		category:  contract.MachineStorageCategoryDatabasesAndBackups,
		managedBy: contract.MachineStorageManagedByMixed,
		relPaths: []string{
			"clawdline.sqlite3",
			"clawdline.sqlite3-wal",
			"clawdline.sqlite3-shm",
			"conversations.sqlite",
			"conversations.sqlite-wal",
			"conversations.sqlite-shm",
			"antigravity-sessions",
			"api-performance",
			"refusal-metrics",
			"backups",
			filepath.Join("cloud", "machine-peers-v1.sqlite"),
			filepath.Join("cloud", "machine-peers-v1.sqlite-wal"),
			filepath.Join("cloud", "machine-peers-v1.sqlite-shm"),
			filepath.Join("cloud", "machine-peers-v1.sqlite-journal"),
		},
	},
	{
		category:  contract.MachineStorageCategoryBrowserProfile,
		managedBy: contract.MachineStorageManagedByMixed,
		relPaths:  []string{"chrome-profile", "browser-shots"},
	},
	{
		category:  contract.MachineStorageCategoryBotRuntime,
		managedBy: contract.MachineStorageManagedByAutomatic,
		relPaths:  []string{"project-assistants"},
	},
	{
		category:  contract.MachineStorageCategoryReportsAndLogs,
		managedBy: contract.MachineStorageManagedByAutomatic,
		relPaths:  []string{"reports", "logs", "service.log", "service.previous.log", "remote-audit.jsonl"},
		countDirs: []string{"reports"},
	},
}

// StorageBreakdownCategoryCount returns the number of categories emitted by ScanStorageBreakdown.
func StorageBreakdownCategoryCount() int {
	return len(storageBreakdownSpecs)
}

// ScanStorageBreakdown walks Clawdline's state directory categories read-only
// using bounded Lstat accounting without following symlinks or returning paths.
// Each category receives an independent StorageBreakdownCategorySecondsLimit
// sub-deadline so one slow directory cannot starve the remaining categories.
// Whenever any bucket is incomplete or unreadable, isLowerBound is set to true
// so callers never present a partial sum as an exact total.
func ScanStorageBreakdown(ctx context.Context, stateDir string, measure func(context.Context, string) (int64, error)) ([]contract.MachineStorageBucket, int64, bool) {
	return ScanStorageBreakdownWithCategoryTimeout(ctx, stateDir, time.Duration(StorageBreakdownCategorySecondsLimit)*time.Second, measure)
}

// ScanStorageBreakdownWithCategoryTimeout runs ScanStorageBreakdown with an
// explicit per-category timeout budget (used by tests to verify isolation).
func ScanStorageBreakdownWithCategoryTimeout(ctx context.Context, stateDir string, perCategory time.Duration, measure func(context.Context, string) (int64, error)) ([]contract.MachineStorageBucket, int64, bool) {
	return scanStorageBreakdownWithMeasure(ctx, stateDir, perCategory, measure)
}

func scanStorageBreakdownWithMeasure(
	ctx context.Context,
	stateDir string,
	perCategory time.Duration,
	measureDir func(context.Context, string) (int64, error),
) ([]contract.MachineStorageBucket, int64, bool) {
	buckets := make([]contract.MachineStorageBucket, 0, len(storageBreakdownSpecs))
	var grandTotal int64
	var anyLower bool
	for _, spec := range storageBreakdownSpecs {
		catCtx := ctx
		var cancel context.CancelFunc
		if perCategory > 0 && ctx.Err() == nil {
			catCtx, cancel = context.WithTimeout(ctx, perCategory)
		}
		bucket := scanOneStorageCategory(catCtx, stateDir, spec, measureDir)
		if cancel != nil {
			cancel()
		}
		buckets = append(buckets, bucket)
		grandTotal += bucket.Bytes
		if bucket.IsLowerBound || !bucket.Known {
			anyLower = true
		}
	}
	sort.Slice(buckets, func(i, j int) bool {
		if buckets[i].Bytes == buckets[j].Bytes {
			return buckets[i].Category < buckets[j].Category
		}
		return buckets[i].Bytes > buckets[j].Bytes
	})
	return buckets, grandTotal, anyLower
}

func scanOneStorageCategory(
	ctx context.Context,
	stateDir string,
	spec storageCategorySpec,
	measureDir func(context.Context, string) (int64, error),
) contract.MachineStorageBucket {
	var bytes int64
	var lower bool
	known := true
	for _, rel := range spec.relPaths {
		if ctx.Err() != nil {
			known = false
			lower = true
			break
		}
		if hasSymlinkComponent(stateDir, rel) {
			continue
		}
		full := filepath.Join(stateDir, rel)
		st, err := os.Lstat(full)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			known = false
			lower = true
			continue
		}
		if st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if !st.IsDir() {
			if st.Size() > 0 {
				bytes += st.Size()
			}
			continue
		}
		n, err := measureDir(ctx, full)
		if n > 0 {
			bytes += n
		}
		if err != nil {
			lower = true
			if !errors.Is(err, taskresource.ErrInventoryIncomplete) {
				known = false
			}
		}
	}
	var items int64
	for _, rel := range spec.countDirs {
		if ctx.Err() != nil {
			known = false
			lower = true
			break
		}
		if hasSymlinkComponent(stateDir, rel) {
			continue
		}
		dirPath := filepath.Join(stateDir, rel)
		st, err := os.Lstat(dirPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			known = false
			lower = true
			continue
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			continue
		}
		f, err := os.Open(dirPath)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				known = false
				lower = true
			}
			continue
		}
		for {
			if ctx.Err() != nil {
				known = false
				lower = true
				break
			}
			batch, rerr := f.ReadDir(256)
			for _, e := range batch {
				if e.Type()&fs.ModeSymlink != 0 {
					continue
				}
				if spec.category == contract.MachineStorageCategoryReportsAndLogs {
					if e.Type().IsRegular() {
						items++
					}
				} else if e.IsDir() {
					items++
				}
			}
			if rerr != nil {
				if !errors.Is(rerr, io.EOF) {
					known = false
					lower = true
				}
				break
			}
		}
		_ = f.Close()
	}
	if !known {
		items = 0
	}
	return contract.MachineStorageBucket{
		Category:     spec.category,
		Known:        known,
		Bytes:        bytes,
		IsLowerBound: lower,
		ManagedBy:    spec.managedBy,
		ItemCount:    items,
	}
}

func hasSymlinkComponent(root, rel string) bool {
	cur := root
	for _, part := range stringsSplitRel(rel) {
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		if err != nil {
			return false
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

func stringsSplitRel(rel string) []string {
	clean := filepath.Clean(rel)
	var parts []string
	for clean != "." && clean != "" && clean != string(filepath.Separator) {
		dir, base := filepath.Split(clean)
		if base != "" {
			parts = append(parts, base)
		}
		clean = filepath.Clean(dir)
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return parts
}
