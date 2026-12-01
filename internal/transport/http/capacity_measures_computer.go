package http

import (
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// computerCapacityMeasures measures every row of the register's "computer"
// area. The computer bridge is not wired into the daemon yet, so its live
// rows say they are unmeasured instead of reading as empty.
func (s *Server) computerCapacityMeasures() map[string]func() capacity.Reading {
	unwired := func() capacity.Reading {
		return capacity.Unmeasured("the computer bridge is not running in this daemon")
	}
	guard := func(note string) func() capacity.Reading {
		return func() capacity.Reading { return capacity.Reading{Known: true, Note: note} }
	}
	return map[string]func() capacity.Reading{
		capacity.ComputerCallSeconds:         guard("per-call deadline"),
		capacity.ComputerLockWaitSeconds:     guard("per-waiter deadline"),
		capacity.ComputerLockWaiters:         unwired,
		capacity.ComputerHolderLapseSeconds:  guard("per-holder lapse"),
		capacity.ComputerAuditRows:           unwired,
		capacity.ComputerAuditPageRows:       guard("per-read cut"),
		capacity.ComputerAuditRowBytes:       guard("per-row cut"),
		capacity.ComputerAllowlistApps:       unwired,
		capacity.ComputerTargetWindows:       unwired,
		capacity.ComputerTargetSnapshots:     unwired,
		capacity.ComputerArgBytes:            guard("per-command guard"),
		capacity.ComputerResultBytes:         guard("per-result guard"),
		capacity.ComputerSnapshotBytes:       guard("per-picture guard"),
		capacity.ComputerSnapshotDimension:   guard("per-picture guard"),
		capacity.ComputerStdinTextBytes:      guard("checked before typing"),
		capacity.ComputerSettingsBytes:       unwired,
		capacity.ComputerDriverLineBytes:     guard("per-line guard"),
		capacity.ComputerDriverDownloadBytes: guard("per-download guard"),
		capacity.ComputerDriverExtractBytes:  guard("per-archive guard"),
		capacity.ComputerPersonPollMS:        guard("panel refresh interval"),
		capacity.ComputerPersonLeaseSeconds:  guard("per-panel lease"),
	}
}
