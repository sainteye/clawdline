package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/resourcefs"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func writeDevStorage(out io.Writer, state, repo string) {
	rootWorktrees := os.Getenv("CLAWDLINE_ROOT_WORKTREES")
	if rootWorktrees == "" {
		rootWorktrees = filepath.Join(state, "root-worktrees")
	}
	taskWorktrees := filepath.Join(state, "worktrees")
	const brokerReclaim = "clawdline resources reclaim --apply"
	const worktreeAudit = "tools/check-worktrees.sh --apply"
	areas := []struct {
		name, path, action string
		limit              int64
	}{
		{"task-resources-v1", filepath.Join(state, "task-resources-v1"),
			cliCopy("ops", "dev.storage_managed_review", "Use clawdline resources list to find the resource. Review a plan before applying it.") +
				"\n    clawdline resources plan RESOURCE_UUID > plan.json\n    clawdline resources apply --plan plan.json --execution EXECUTION_UUID",
			capacity.DevManagedResourcesBytesLimit},
		{"tasks", filepath.Join(state, "tasks"), brokerReclaim, capacity.DevTaskDataBytesLimit},
		{"worktrees", taskWorktrees, brokerReclaim, capacity.DevTaskWorktreesBytesLimit},
		{"root-worktrees", rootWorktrees, worktreeAudit, capacity.DevRootWorktreesBytesLimit},
		{cliCopy("ops", "dev.storage_temp_worktrees", "Temporary Git worktrees (this repository)"), "",
			cliCopy("ops", "dev.storage_temp_review", "Review ownership with tools/check-worktrees.sh"), capacity.DevTempWorktreesBytesLimit},
		{"root-assignments", filepath.Join(state, "root-assignments"),
			cliCopy("ops", "dev.storage_assignment_review", "Have the assignment owner preserve and dispose of its files."), capacity.DevRootAssignmentsBytesLimit},
	}

	ctx, cancel := context.WithTimeout(context.Background(), capacity.DevStorageScanSecondsLimit*time.Second)
	defer cancel()
	type reading struct {
		bytes int64
		err   error
	}
	readings := make([]reading, len(areas))
	var scans sync.WaitGroup
	for i, area := range areas {
		scans.Go(func() {
			if area.path != "" {
				readings[i].bytes, readings[i].err = devStorageSize(ctx, area.path)
				return
			}
			readings[i].bytes, readings[i].err = devTempWorktreeBytes(ctx, repo, taskWorktrees, rootWorktrees)
		})
	}
	scans.Wait()

	fmt.Fprintln(out, cliCopy("ops", "dev.storage_heading", "Clawdline disk usage (advisory)"))
	const gibibyte = 1 << 30
	for i, area := range areas {
		r := readings[i]
		used, limit := float64(r.bytes)/gibibyte, float64(area.limit)/gibibyte
		var line string
		switch {
		case r.err == nil && r.bytes > area.limit:
			line = fmt.Sprintf(cliCopy("ops", "dev.storage_above", "%.2f GiB / %.0f GiB (over threshold)"), used, limit)
		case r.err == nil:
			line = fmt.Sprintf(cliCopy("ops", "dev.storage_within", "%.2f GiB / %.0f GiB (within threshold)"), used, limit)
		case r.bytes > area.limit:
			line = fmt.Sprintf(cliCopy("ops", "dev.storage_above_partial", "at least %.2f GiB / %.0f GiB (over threshold, incomplete scan)"), used, limit)
		case r.bytes > 0:
			line = fmt.Sprintf(cliCopy("ops", "dev.storage_partial", "at least %.2f GiB / %.0f GiB (threshold status unknown)"), used, limit)
		default:
			line = fmt.Sprintf(cliCopy("ops", "dev.storage_unknown", "usage unknown / %.0f GiB (threshold status unknown)"), limit)
		}
		fmt.Fprintf(out, "  %s — %s\n    %s\n", area.name, line, area.action)
	}
}

func devStorageSize(ctx context.Context, path string) (int64, error) {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	return resourcefs.DevStorageSize(ctx, path)
}

func devTempWorktreeBytes(ctx context.Context, repo string, managedRoots ...string) (int64, error) {
	var g git.Git
	checkouts, err := g.Worktrees(ctx, repo)
	if err != nil {
		return 0, err
	}
	tmpRoots := []string{devStorageRealPath(os.TempDir())}
	if filepath.IsAbs("/tmp") {
		tmpRoots = append(tmpRoots, devStorageRealPath("/tmp"))
	}
	for i, root := range managedRoots {
		managedRoots[i] = devStorageRealPath(root)
	}
	var seen []string
	var total int64
	var scanErr error
	for i, row := range checkouts {
		if i == 0 { // The first entry is the primary checkout.
			continue
		}
		path := devStorageRealPath(row.Path)
		if !devStorageUnder(path, tmpRoots) || devStorageUnder(path, managedRoots) || devStorageUnder(path, seen) {
			continue
		}
		seen = append(seen, path)
		n, err := devStorageSize(ctx, row.Path)
		total += n
		if err != nil {
			scanErr = err
		}
		if ctx.Err() != nil {
			return total, ctx.Err()
		}
	}
	return total, scanErr
}

func devStorageRealPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

func devStorageUnder(path string, roots []string) bool {
	for _, root := range roots {
		rel, err := filepath.Rel(root, path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
