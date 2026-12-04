package orchestrator

import (
	"context"
	"errors"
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
			"backups",
			filepath.Join("cloud", "machine-peers-v1.sqlite"),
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
func ScanStorageBreakdown(ctx context.Context, stateDir string) ([]contract.MachineStorageBucket, int64, bool) {
	buckets := make([]contract.MachineStorageBucket, 0, len(storageBreakdownSpecs))
	var grandTotal int64
	var anyLower bool
	for _, spec := range storageBreakdownSpecs {
		var bytes int64
		var lower bool
		known := true
		for _, rel := range spec.relPaths {
			full := filepath.Join(stateDir, rel)
			st, err := os.Lstat(full)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				known = false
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
				if errors.Is(err, resourcefs.ErrInventoryIncomplete) {
					lower = true
				} else {
					known = false
				}
			}
		}
		var items int64
		for _, rel := range spec.countDirs {
			if entries, err := os.ReadDir(filepath.Join(stateDir, rel)); err == nil {
				items += int64(len(entries))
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
		if lower {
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
