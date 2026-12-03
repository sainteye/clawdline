package capacity

// Rows of the computer bridge (internal/app/computerbridge).
const (
	ComputerCallSeconds         = "computer.call_seconds"
	ComputerLockWaitSeconds     = "computer.lock_wait_seconds"
	ComputerApprovalWaitSeconds = "computer.approval_wait_seconds"
	ComputerLockWaiters         = "computer.lock_waiters"
	ComputerHolderLapseSeconds  = "computer.holder_lapse_seconds"
	ComputerAuditRows           = "computer.audit_rows"
	ComputerAuditPageRows       = "computer.audit_page_rows"
	ComputerAuditRowBytes       = "computer.audit_row_bytes"
	ComputerAllowlistApps       = "computer.allowlist_apps"
	ComputerTargetWindows       = "computer.target_windows"
	ComputerTargetSnapshots     = "computer.target_snapshots"
	ComputerArgBytes            = "computer.command_arg_bytes"
	ComputerResultBytes         = "computer.result_bytes"
	ComputerSnapshotBytes       = "computer.snapshot_bytes"
	ComputerSnapshotDimension   = "computer.snapshot_dimension"
	ComputerStdinTextBytes      = "computer.stdin_text_bytes"
	ComputerSettingsBytes       = "computer.settings_bytes"
	ComputerDriverLineBytes     = "computer.driver_line_bytes"
	ComputerDriverStderrBytes   = "computer.driver_stderr_bytes"
	ComputerSnapshotElements    = "computer.snapshot_elements"
	ComputerDriverDownloadBytes = "computer.driver_download_bytes"
	ComputerDriverExtractBytes  = "computer.driver_extract_bytes"
	ComputerPersonPollMS        = "computer.person_poll_milliseconds"
	ComputerPersonLeaseSeconds  = "computer.person_lease_seconds"
)

func computerRefuse(name string, unit Unit, limit int64, source string) Entry {
	e := Entry{Name: name, Class: Buffer, Unit: unit, Limit: limit, AtLimit: Refuse,
		Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon}
	if source != "" {
		e.Sources = []string{"internal/app/computerbridge." + source}
	}
	return e
}

// computerBounds is every registered row named computer.*.
func computerBounds() []Entry {
	return []Entry{
		// A call past this has unknown delivery: computer_timeout, driver quarantined, never retried.
		computerRefuse(ComputerCallSeconds, Seconds, 55, ""),
		// A waiter past this is told computer_busy with the holder's name.
		computerRefuse(ComputerLockWaitSeconds, Seconds, 30, ""),
		// A call the person has not approved by then is refused computer_approval_timeout; the driver is never called.
		computerRefuse(ComputerApprovalWaitSeconds, Seconds, 120, ""),
		computerRefuse(ComputerLockWaiters, Rows, 16, "MaxLockWaiters"),
		// A holder idle this long, or no longer live, loses the lock after draining.
		{Name: ComputerHolderLapseSeconds, Class: Idempotency, Unit: Seconds, Limit: 20, AtLimit: Expire,
			Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon},
		{
			// What agents did on the computer, without typed text; the oldest row goes first.
			Name: ComputerAuditRows, Class: Journal, Unit: Rows, Limit: 2000, AtLimit: EvictOldest,
			Told: []Channel{Diagnostics}, EvictedBy: Daemon, Routine: true,
			Sources: []string{"internal/app/computerbridge.MaxAuditRows"},
		},
		{Name: ComputerAuditPageRows, Class: Buffer, Unit: Rows, Limit: 200, AtLimit: Coalesce,
			Told: []Channel{Diagnostics}, EvictedBy: Daemon,
			Sources: []string{"internal/app/computerbridge.MaxAuditPageRows"}},
		{Name: ComputerAuditRowBytes, Class: Buffer, Unit: Bytes, Limit: 4 << 10, AtLimit: Coalesce,
			Told: []Channel{Diagnostics}, EvictedBy: Daemon,
			Sources: []string{"internal/app/computerbridge.MaxAuditRowBytes", "cmd/clawdline.maxDriverErrorBytes"}},
		computerRefuse(ComputerAllowlistApps, Rows, 128, "MaxAllowlistApps"),
		{Name: ComputerTargetWindows, Class: Observation, Unit: Rows, Limit: 256, AtLimit: EvictOldest,
			Told: []Channel{Diagnostics}, EvictedBy: Daemon, Routine: true,
			Sources: []string{"internal/app/computerbridge.MaxTargetWindows"}},
		{Name: ComputerTargetSnapshots, Class: Observation, Unit: Rows, Limit: 64, AtLimit: EvictOldest,
			Told: []Channel{Diagnostics}, EvictedBy: Daemon, Routine: true,
			Sources: []string{"internal/app/computerbridge.MaxTargetSnapshots"}},
		computerRefuse(ComputerArgBytes, Bytes, 64<<10, "MaxArgBytes"),
		computerRefuse(ComputerResultBytes, Bytes, 768<<10, "MaxResultBytes"),
		computerRefuse(ComputerSnapshotBytes, Bytes, 512<<10, "MaxSnapshotBytes"),
		computerRefuse(ComputerSnapshotDimension, Pixels, 1280, "MaxSnapshotDimension"),
		computerRefuse(ComputerStdinTextBytes, Bytes, 16<<10, "MaxStdinTextBytes"),
		computerRefuse(ComputerSettingsBytes, Bytes, 64<<10, "MaxSettingsBytes"),
		{Name: ComputerDriverLineBytes, Class: Buffer, Unit: Bytes, Limit: 12 << 20, AtLimit: Refuse,
			Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon,
			Sources: []string{"internal/app/computerbridge.MaxDriverLineBytes", "internal/adapters/cuadriver.MaxResponseBytes"}},
		{Name: ComputerDriverStderrBytes, Class: Buffer, Unit: Bytes, Limit: 64 << 10, AtLimit: Coalesce,
			Told: []Channel{Diagnostics}, EvictedBy: Daemon,
			Sources: []string{"internal/adapters/agentdesktop.MaxStderrBytes"}},
		{Name: ComputerSnapshotElements, Class: Buffer, Unit: Rows, Limit: 2000, AtLimit: Coalesce,
			Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon,
			Sources: []string{"cmd/clawdline.maxSnapshotElements"}},
		{Name: ComputerDriverDownloadBytes, Class: Buffer, Unit: Bytes, Limit: 64 << 20, AtLimit: Refuse,
			Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon,
			Sources: []string{"internal/app/computerbridge.MaxDriverDownloadBytes", "internal/adapters/cuadriver.MaxDownloadBytes"}},
		{Name: ComputerDriverExtractBytes, Class: Buffer, Unit: Bytes, Limit: 128 << 20, AtLimit: Refuse,
			Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon,
			Sources: []string{"internal/app/computerbridge.MaxDriverExtractBytes", "internal/adapters/cuadriver.MaxExtractBytes"}},
		{Name: ComputerPersonPollMS, Class: Buffer, Unit: Milliseconds, Limit: 1000, AtLimit: Coalesce,
			Told: []Channel{Diagnostics}, EvictedBy: Daemon},
		// A takeover panel not renewed within this lease ends the takeover after draining.
		{Name: ComputerPersonLeaseSeconds, Class: Idempotency, Unit: Seconds, Limit: 120, AtLimit: Expire,
			Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon},
	}
}
