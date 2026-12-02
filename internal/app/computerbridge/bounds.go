// Package computerbridge governs agent computer control: one lock holder at a
// time, a person's takeover, the app policy, bound targets, a private audit
// and a fail-closed driver quarantine. Every bound here is registered in
// internal/domain/capacity/register_computer.go.
package computerbridge

const (
	// CallTimeoutSeconds is the most one driver call may take; past it the
	// delivery is unknown and the driver is quarantined.
	CallTimeoutSeconds = 55
	// ApprovalWaitSeconds is how long an agent call waits for the person's
	// approval before computer_approval_timeout; the driver timeout starts
	// only after approval.
	ApprovalWaitSeconds = 120
	// LockWaitSeconds is how long a caller waits for the lock before
	// computer_busy names the holder.
	LockWaitSeconds = 30
	// MaxLockWaiters callers may wait at once; one more is computer_queue_full.
	MaxLockWaiters = 16
	// HolderLapseSeconds without activity lets the lock go.
	HolderLapseSeconds = 20
	// MaxAuditRows are kept; the file is rewritten at twice this.
	MaxAuditRows = 2000
	// MaxAuditPageRows is the most one audit read returns.
	MaxAuditPageRows = 200
	// MaxAuditRowBytes is one encoded audit row; longer fields are cut.
	MaxAuditRowBytes = 4 << 10
	// MaxAllowlistApps is the most apps a person may allow.
	MaxAllowlistApps = 128
	// MaxTargetWindows apps and windows are remembered per lock epoch.
	MaxTargetWindows = 256
	// MaxTargetSnapshots window snapshots are remembered per lock epoch.
	MaxTargetSnapshots = 64
	// MaxArgBytes is one call's arguments.
	MaxArgBytes = 64 << 10
	// MaxResultBytes is one driver result.
	MaxResultBytes = 768 << 10
	// MaxSnapshotBytes is one captured picture.
	MaxSnapshotBytes = 512 << 10
	// MaxSnapshotDimension is a captured picture's longest side, in pixels.
	MaxSnapshotDimension = 1280
	// MaxStdinTextBytes is one secret read from a handoff.
	MaxStdinTextBytes = 16 << 10
	// MaxSettingsBytes is the settings file.
	MaxSettingsBytes = 64 << 10
	// MaxDriverLineBytes is one line the driver writes.
	MaxDriverLineBytes = 12 << 20
	// MaxDriverDownloadBytes is a driver download.
	MaxDriverDownloadBytes = 64 << 20
	// MaxDriverExtractBytes is a driver archive once extracted.
	MaxDriverExtractBytes = 128 << 20
	// PersonPollIntervalMS is how often a takeover panel refreshes.
	PersonPollIntervalMS = 1000
	// PersonLeaseSeconds is a takeover panel's lease between renewals.
	PersonLeaseSeconds = 120
)
