package capacity

import "github.com/sainteye/clawdline/internal/domain/taskresource"

const (
	LegacySweepIntervalSecondsLimit = 60 * 60
	LegacyScratchSweepRowsLimit     = 64
	LegacyOtherSweepRowsLimit       = 192
)

// MachineDiskLow is the low free-space alert row.
const MachineDiskLow = "resources.disk_low_free_bytes"

// Dev build diagnostics report whole-directory usage, including data outside
// the broker's cleanup authority.
const (
	DevManagedResourcesBytesLimit = taskresource.CacheTotalBytesLimit + taskresource.ScratchTotalBytesLimit
	DevTaskDataBytesLimit         = taskresource.ScratchTotalBytesLimit
	DevTaskWorktreesBytesLimit    = 8 << 30
	DevRootWorktreesBytesLimit    = 4 << 30
	DevTempWorktreesBytesLimit    = 4 << 30
	DevRootAssignmentsBytesLimit  = 1 << 30
	DevStorageScanSecondsLimit    = 10
)

func devStorageToolBounds() []Entry {
	return []Entry{
		{Name: "build.managed_resources_warning_bytes", Class: Buffer, Unit: Bytes, Limit: DevManagedResourcesBytesLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/capacity.DevManagedResourcesBytesLimit"}},
		{Name: "build.task_data_warning_bytes", Class: Buffer, Unit: Bytes, Limit: DevTaskDataBytesLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/capacity.DevTaskDataBytesLimit"}},
		{Name: "build.task_worktree_warning_bytes", Class: Buffer, Unit: Bytes, Limit: DevTaskWorktreesBytesLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/capacity.DevTaskWorktreesBytesLimit"}},
		{Name: "build.root_worktree_warning_bytes", Class: Buffer, Unit: Bytes, Limit: DevRootWorktreesBytesLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/capacity.DevRootWorktreesBytesLimit"}},
		{Name: "build.temp_worktree_warning_bytes", Class: Buffer, Unit: Bytes, Limit: DevTempWorktreesBytesLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/capacity.DevTempWorktreesBytesLimit"}},
		{Name: "build.root_assignment_warning_bytes", Class: Buffer, Unit: Bytes, Limit: DevRootAssignmentsBytesLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/capacity.DevRootAssignmentsBytesLimit"}},
		{Name: "build.storage_scan_seconds", Class: Buffer, Unit: Seconds, Limit: DevStorageScanSecondsLimit, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/capacity.DevStorageScanSecondsLimit"}},
	}
}

// resourceBounds registers retention, accounting and admission for disposable data.
func resourceBounds() []Entry {
	return []Entry{
		{Name: "resources.legacy_sweep_interval_seconds", Class: Buffer, Unit: Seconds, Limit: LegacySweepIntervalSecondsLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/capacity.LegacySweepIntervalSecondsLimit"}},
		{Name: "resources.legacy_scratch_sweep_rows", Class: Buffer, Unit: Rows, Limit: LegacyScratchSweepRowsLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/capacity.LegacyScratchSweepRowsLimit"}},
		{Name: "resources.legacy_other_sweep_rows", Class: Buffer, Unit: Rows, Limit: LegacyOtherSweepRowsLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/capacity.LegacyOtherSweepRowsLimit"}},
		{Name: "resources.ready_seconds", Class: Cache, Unit: Seconds, Limit: taskresource.PreparationReadySecondsLimit, AtLimit: Expire, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.PreparationReadySecondsLimit"}},
		{Name: "resources.admission_measurement_attempts", Class: Buffer, Unit: Rows, Limit: taskresource.AdmissionMeasurementAttemptsLimit, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.AdmissionMeasurementAttemptsLimit"}},
		{Name: "resources.measurement_retry_seconds", Class: Buffer, Unit: Seconds, Limit: taskresource.MeasurementRetrySecondsLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.MeasurementRetrySecondsLimit"}},
		{Name: "resources.scan_files", Class: Buffer, Unit: Rows, Limit: taskresource.FilesLimit, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.FilesLimit"}},
		{Name: "resources.scratch_seconds", Class: Work, Unit: Seconds, Limit: taskresource.ScratchRetentionSecondsLimit, AtLimit: EvictOldest, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.ScratchRetentionSecondsLimit"}},
		// A finished task's artifacts/ go once it has been over this long
		// since it ended with its landing settled; result.json, task.json and
		// the landing stay, and the reclaim row says the files expired.
		{Name: ResourceArtifactRetention, Class: Work, Unit: Seconds, Limit: taskresource.ArtifactRetentionSecondsLimit, AtLimit: EvictOldest, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.ArtifactRetentionSecondsLimit"}},
		{Name: "resources.log_seconds", Class: DiagnosticLog, Unit: Seconds, Limit: taskresource.LogRetentionSecondsLimit, AtLimit: Rotate, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.LogRetentionSecondsLimit"}},
		{Name: "resources.cache_bytes", Class: Cache, Unit: Bytes, Limit: taskresource.CacheBytesLimit, AtLimit: EvictOldest, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.CacheBytesLimit"}},
		{Name: "resources.cache_total_bytes", Class: Cache, Unit: Bytes, Limit: taskresource.CacheTotalBytesLimit, AtLimit: EvictOldest, Told: []Channel{Diagnostics, Notice}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.CacheTotalBytesLimit"}},
		{Name: "resources.scratch_total_bytes", Class: Work, Unit: Bytes, Limit: taskresource.ScratchTotalBytesLimit, AtLimit: EvictOldest, Told: []Channel{Diagnostics, Notice}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.ScratchTotalBytesLimit"}},
		{Name: "resources.disk_reserve_bytes", Class: Buffer, Unit: Bytes, Limit: taskresource.DiskReserveBytesLimit, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.DiskReserveBytesLimit"}},
		// Free space on the daemon's filesystem. Below the limit the person is
		// told once per notice cooldown, with the largest measured sources;
		// coming back above it is only written down.
		{Name: MachineDiskLow, Class: Buffer, Unit: Bytes, Limit: taskresource.LowDiskAlertBytesLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics, Notice}, EvictedBy: Person, QuietRecovery: true, Sources: []string{"internal/domain/taskresource.LowDiskAlertBytesLimit"}},
		{Name: "resources.disk_source_scan_files", Class: Buffer, Unit: Rows, Limit: taskresource.DiskSourceScanFilesLimit, AtLimit: Refuse, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.DiskSourceScanFilesLimit"}},
		// Online shared_go go-build Lstat measurement and single-file LRU trim
		// keep recently used entries and report a lower bound above this file count.
		{Name: "resources.shared_go_build_scan_files", Class: Buffer, Unit: Rows, Limit: taskresource.SharedGoBuildScanFilesLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.SharedGoBuildScanFilesLimit"}},
		{Name: "resources.shared_go_build_protect_seconds", Class: Cache, Unit: Seconds, Limit: taskresource.SharedGoBuildProtectSecondsLimit, AtLimit: EvictOldest, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.SharedGoBuildProtectSecondsLimit"}},
		{Name: "resources.merged_branch_retention_seconds", Class: Work, Unit: Seconds, Limit: 7 * 24 * 60 * 60, AtLimit: EvictOldest, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/app/orchestrator/beatsvc.MergedBranchRetentionSecondsLimit"}},
		{Name: "resources.root_worktree_retention_seconds", Class: Work, Unit: Seconds, Limit: 7 * 24 * 60 * 60, AtLimit: EvictOldest, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/app/orchestrator/brokerstate.RootWorktreeRetentionSecondsLimit"}},
		{Name: "resources.review_scratch_seconds", Class: Work, Unit: Seconds, Limit: taskresource.ReviewScratchRetentionSecondsLimit, AtLimit: EvictOldest, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.ReviewScratchRetentionSecondsLimit"}},
		{Name: "resources.root_cache_seconds", Class: Cache, Unit: Seconds, Limit: 7 * 24 * 60 * 60, AtLimit: EvictOldest, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/app/orchestrator/brokerstate.RootAssignmentCacheRetentionSecondsLimit"}},
		{Name: "resources.storage_breakdown_category_seconds", Class: Buffer, Unit: Seconds, Limit: 5, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/app/orchestrator/brokerstate.StorageBreakdownCategorySecondsLimit"}},
		{Name: "resources.ownership_manifest_bytes", Class: Buffer, Unit: Bytes, Limit: 1 << 20, AtLimit: Refuse, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/adapters/install.OwnershipManifestBytesLimit"}},
		{Name: "resources.storage_breakdown_refresh_seconds", Class: Buffer, Unit: Seconds, Limit: 30 * 60, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/daemon/observability.StorageBreakdownRefreshSecondsLimit"}},
		{Name: "resources.storage_breakdown_debounce_seconds", Class: Buffer, Unit: Seconds, Limit: 10, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/daemon/observability.StorageBreakdownDebounceSecondsLimit"}},
		{Name: "resources.page_rows", Class: Buffer, Unit: Rows, Limit: taskresource.PageRowsLimit, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/taskresource.PageRowsLimit"}},
		{Name: ResourceCleanupBatchRows, Class: Buffer, Unit: Rows, Limit: ResourceCleanupBatchRowsLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/capacity.ResourceCleanupBatchRowsLimit"}},
		{Name: ResourceCleanupItemSeconds, Class: Buffer, Unit: Seconds, Limit: ResourceCleanupItemSecondsLimit, AtLimit: Refuse, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/capacity.ResourceCleanupItemSecondsLimit"}},
		{Name: ResourceCleanupPlanAttempts, Class: Buffer, Unit: Rows, Limit: ResourceCleanupPlanAttemptsLimit, AtLimit: Refuse, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/capacity.ResourceCleanupPlanAttemptsLimit"}},
		{Name: ResourceCleanupBackoffSeconds, Class: Buffer, Unit: Seconds, Limit: ResourceCleanupBackoffSecondsLimit, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/capacity.ResourceCleanupBackoffSecondsLimit"}},
		{Name: ResourceProcessTableSeconds, Class: Buffer, Unit: Seconds, Limit: ResourceProcessTableSecondsLimit, AtLimit: Refuse, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/capacity.ResourceProcessTableSecondsLimit"}},
		{Name: ResourceProcessTableReads, Class: Buffer, Unit: Rows, Limit: ResourceProcessTableReadsLimit, AtLimit: Refuse, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/capacity.ResourceProcessTableReadsLimit", "internal/app/orchestrator/beatsvc.package:chan(capacity.ResourceProcessTableReadsLimit)"}},
	}
}
