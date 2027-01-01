package orchestratorhttp

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// ResourcesCapacityMeasures reports the managed resource bounds and usage.
func (s *Service) ResourcesCapacityMeasures() map[string]func() capacity.Reading {
	return map[string]func() capacity.Reading{
		"resources.admission_measurement_attempts": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "a managed usage revision conflict allows one new scan per admission measurement; read failures are returned directly"}
		},
		"resources.measurement_retry_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, WindowSeconds: taskresource.MeasurementRetrySecondsLimit, Note: "retry interval sent when concurrent changes invalidate the admission measurements"}
		},
		"resources.ready_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, WindowSeconds: taskresource.PreparationReadySecondsLimit, Note: "readiness expires and is consumed once; policy, allocation, use and service incarnation changes require fresh preparation"}
		},
		"resources.scratch_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, WindowSeconds: taskresource.ScratchRetentionSecondsLimit, Note: "per-completed-owner retention; presence and preservation are checked independently"}
		},
		"resources.log_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, WindowSeconds: taskresource.LogRetentionSecondsLimit, Note: "non-artifact execution-log retention; artifacts follow resources.artifact_seconds"}
		},
		capacity.ResourceArtifactRetention: func() capacity.Reading {
			return capacity.Reading{Known: true, WindowSeconds: taskresource.ArtifactRetentionSecondsLimit, Note: "per-task artifact retention after the task ended and its landing settled; pins, pending landings, unknown end times and open readers keep the files"}
		},
		"resources.page_rows": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-inspection-page admission guard"}
		},
		capacity.ResourceCleanupBatchRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-page resource discovery bound for automatic cleanup"}
		},
		capacity.ResourceCleanupItemSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, WindowSeconds: capacity.ResourceCleanupItemSecondsLimit, Note: "time budget for one automatic cleanup item, including any replan"}
		},
		capacity.ResourceCleanupPlanAttempts: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "plan attempt bound for one automatic cleanup item"}
		},
		capacity.ResourceCleanupBackoffSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, WindowSeconds: capacity.ResourceCleanupBackoffSecondsLimit, Note: "retry delay when automatic cleanup cannot read the registry or enter maintenance"}
		},
		capacity.ResourceProcessTableReads: func() capacity.Reading {
			active, stalled := beatsvc.ProcessTableReadStatus()
			return capacity.Reading{Known: true, Used: int64(active), Failing: stalled, Note: "occupied process-table read slots, including reads still running after their callers stopped waiting"}
		},
		capacity.ResourceProcessTableSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, WindowSeconds: capacity.ResourceProcessTableSecondsLimit, Note: "per-query wait budget, including waiting for a read slot"}
		},
		"resources.legacy_sweep_interval_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, WindowSeconds: capacity.LegacySweepIntervalSecondsLimit, Note: "interval between automatic legacy sweeps"}
		},
		"resources.legacy_scratch_sweep_rows": noteReading("task scratch candidates per sweep, independent of the other lane"),
		"resources.legacy_other_sweep_rows":   noteReading("other legacy task candidates per sweep, with a separate cursor"),
		"resources.scan_files": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-resource filesystem scan guard; incomplete scans never authorize deletion"}
		},
		"resources.cache_bytes":         func() capacity.Reading { return s.resourceUsageReading("cache") },
		"resources.cache_total_bytes":   func() capacity.Reading { return s.resourceUsageReading("cache_total") },
		"resources.scratch_total_bytes": func() capacity.Reading { return s.resourceUsageReading("scratch") },
		capacity.MachineDiskLow: func() capacity.Reading {
			rt := s.snapshot()
			if rt.Store == nil {
				return capacity.Unmeasured("no store")
			}
			r := rt.Store.Reading(rt.StateDir)
			if !r.HasDiskFree {
				return capacity.Unmeasured("filesystem free space is unavailable")
			}
			return lowDiskReading(r.DiskFree)
		},
		"resources.disk_source_scan_files": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-source file bound for a low free-space notice; a larger source is unmeasured"}
		},
		"resources.shared_go_build_scan_files": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-pass file bound for online shared_go go-build Lstat accounting and single-file LRU trim"}
		},
		"resources.shared_go_build_protect_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "two-hour protection window keeping recently used shared_go go-build entries during online trim"}
		},
		"resources.merged_branch_retention_seconds":    noteReading("retention horizon after a clawdline/task/<uuid> branch lands before CAS deletion removes the ref"),
		"resources.root_worktree_retention_seconds":    noteReading("retention horizon after a clean landed Root worktree becomes idle before periodic sweep removes it"),
		"resources.review_scratch_seconds":             noteReading("shorter two-hour work/ scratch retention window for succeeded read-only/review tasks with no write claims or worktree"),
		"resources.root_cache_seconds":                 noteReading("retention horizon before idle, Go-cache-verified root-assignments/<id>/go-cache directories are reclaimed"),
		"resources.storage_breakdown_category_seconds": noteReading("per-category scan time budget so one slow directory marks only its own bucket as a lower bound"),
		"resources.ownership_manifest_bytes":           noteReading("maximum byte size read from install-ownership.json when verifying external purge artifacts"),
		"resources.storage_breakdown_refresh_seconds":  noteReading("background coalesced refresh interval for /v1/machine/storage/breakdown"),
		"resources.storage_breakdown_debounce_seconds": noteReading("minimum interval coalescing manual storage breakdown refresh requests"),
		"resources.disk_reserve_bytes": func() capacity.Reading {
			rt := s.snapshot()
			if rt.Store == nil {
				return capacity.Unmeasured("no store")
			}
			r := rt.Store.Reading(rt.StateDir)
			if !r.HasDiskFree {
				return capacity.Unmeasured("filesystem free space is unavailable")
			}
			return capacity.Reading{Known: true, DiskFree: r.DiskFree, HasDiskFree: true, Failing: r.DiskFree < taskresource.DiskReserveBytesLimit, Note: "new managed builds require the filesystem reserve; running jobs are not killed"}
		},
	}
}

// Resource scans are scheduled work, never a recursive walk on every dashboard
// read. Until a registered resource has a measured sweep, its usage stays unknown.
func (s *Service) resourceUsageReading(kind string) capacity.Reading {
	b := s.broker()
	if b == nil || b.Ledger.Resources.Managed == nil {
		return capacity.Unmeasured("resource service unavailable")
	}
	u := b.Ledger.Resources.Managed.Usage()
	if !u.Known {
		return capacity.Unmeasured("registered resource usage awaits a verified sweep")
	}
	used := u.LargestCache
	switch kind {
	case "cache_total":
		used = u.CacheTotal
	case "scratch":
		used = u.ScratchTotal
	}
	return capacity.Reading{Known: true, Used: used, Note: "last explicit or background resource measurement; admission rechecks before new work"}
}

// lowDiskReading counts the shortfall below the alert value, so the row is ok
// with room to spare and full (one notice per cooldown) below it.
func lowDiskReading(free int64) capacity.Reading {
	short := max(taskresource.LowDiskAlertBytesLimit-free, 0)
	return capacity.Reading{Known: true, Used: short, DiskFree: free, HasDiskFree: true,
		Failing: free < taskresource.LowDiskAlertBytesLimit,
		Note:    "used is the shortfall below the alert value; nothing is removed by this row"}
}

// lowDiskSourceTimeout bounds the whole largest-source measurement.
const lowDiskSourceTimeout = 20 * time.Second

// LowDiskSources measures the usual large users: the default Go build cache,
// this daemon's task data and the shared temporary directory. Each is bounded
// by file count; a source that cannot be read is reported unmeasured.
func (s *Service) LowDiskSources(ctx context.Context) []capacity.DiskSource {
	rt := s.snapshot()
	ctx, cancel := context.WithTimeout(ctx, lowDiskSourceTimeout)
	defer cancel()
	tmp := "/tmp"
	if runtime.GOOS == "windows" {
		tmp = os.TempDir()
	}
	paths := []struct{ what, dir string }{
		{"gocache", defaultGoCache()},
		{"tasks", filepath.Join(rt.StateDir, "tasks")},
		{"tmp", tmp},
	}
	out := make([]capacity.DiskSource, 0, len(paths))
	for _, p := range paths {
		src := capacity.DiskSource{What: p.what}
		if p.dir != "" && rt.TreeBytes != nil {
			if n, complete, err := rt.TreeBytes(ctx, p.dir, taskresource.DiskSourceScanFilesLimit); err == nil {
				src.Bytes, src.Known, src.Complete = n, true, complete
			}
		}
		out = append(out, src)
	}
	return out
}

// defaultGoCache is the cache Go uses without GOCACHE: the user cache
// directory's go-build. A daemon need not have `go` on its PATH.
func defaultGoCache() string {
	if v := os.Getenv("GOCACHE"); v != "" && v != "off" && filepath.IsAbs(v) {
		return v
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "go-build")
}

func noteReading(note string) func() capacity.Reading {
	return func() capacity.Reading { return capacity.Reading{Known: true, Note: note} }
}
