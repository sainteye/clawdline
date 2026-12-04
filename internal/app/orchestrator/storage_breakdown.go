package orchestrator

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/sainteye/clawdline/internal/adapters/resourcefs"
	"github.com/sainteye/clawdline/internal/contract"
)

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
// Whenever any bucket is incomplete or unreadable, isLowerBound is set to true
// so callers never present a partial sum as an exact total.
func ScanStorageBreakdown(ctx context.Context, stateDir string) ([]contract.MachineStorageBucket, int64, bool) {
	buckets := make([]contract.MachineStorageBucket, 0, len(storageBreakdownSpecs))
	var grandTotal int64
	var anyLower bool
	for _, spec := range storageBreakdownSpecs {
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
			n, err := resourcefs.DevStorageSize(ctx, full)
			if n > 0 {
				bytes += n
			}
			if err != nil {
				lower = true
				if !errors.Is(err, resourcefs.ErrInventoryIncomplete) {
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
			entries, err := os.ReadDir(dirPath)
			if err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					known = false
					lower = true
				}
				continue
			}
			for _, e := range entries {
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
		}
		buckets = append(buckets, contract.MachineStorageBucket{
			Category:     spec.category,
			Known:        known,
			Bytes:        bytes,
			IsLowerBound: lower,
			ManagedBy:    spec.managedBy,
			ItemCount:    items,
		})
		grandTotal += bytes
		if lower || !known {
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
