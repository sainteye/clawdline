package http

import (
	"encoding/json"

	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func computerSettingsBytes(st computerbridge.Status) int {
	raw, _ := json.MarshalIndent(st.Settings, "", "  ")
	return len(raw)
}

// computerCapacityMeasures measures every row of the register's "computer"
// area from the live bridge; per-call guards report no occupancy.
func (s *Server) computerCapacityMeasures() map[string]func() capacity.Reading {
	live := func(read func(computerbridge.Status) int) func() capacity.Reading {
		return func() capacity.Reading {
			b := s.computerBridge()
			if b == nil {
				return capacity.Reading{Known: false, Note: "computer service not wired"}
			}
			return capacity.Reading{Known: true, Used: int64(read(b.Status()))}
		}
	}
	guard := func(note string) func() capacity.Reading {
		return func() capacity.Reading { return capacity.Reading{Known: true, Note: note} }
	}
	return map[string]func() capacity.Reading{
		capacity.ComputerCallSeconds:         guard("per-call deadline"),
		capacity.ComputerLockWaitSeconds:     guard("per-waiter deadline"),
		capacity.ComputerApprovalWaitSeconds: guard("per-request approval wait"),
		capacity.ComputerLockWaiters:         live(func(st computerbridge.Status) int { return st.Waiters }),
		capacity.ComputerHolderLapseSeconds:  guard("per-holder lapse"),
		capacity.ComputerAuditRows:           live(func(st computerbridge.Status) int { return st.AuditRows }),
		capacity.ComputerAuditPageRows:       guard("per-read cut"),
		capacity.ComputerAuditRowBytes:       guard("per-row cut"),
		capacity.ComputerAllowlistApps:       live(func(st computerbridge.Status) int { return len(st.Settings.AllowedApps) }),
		capacity.ComputerTargetWindows:       live(func(st computerbridge.Status) int { return st.TargetWindows }),
		capacity.ComputerTargetSnapshots:     live(func(st computerbridge.Status) int { return st.TargetSnaps }),
		capacity.ComputerArgBytes:            guard("per-command guard"),
		capacity.ComputerResultBytes:         guard("per-result guard"),
		capacity.ComputerSnapshotBytes:       guard("per-picture guard"),
		capacity.ComputerSnapshotDimension:   guard("per-picture guard"),
		capacity.ComputerStdinTextBytes:      guard("checked before typing"),
		capacity.ComputerSettingsBytes:       live(computerSettingsBytes),
		capacity.ComputerDriverLineBytes:     guard("per-line guard"),
		capacity.ComputerDriverStderrBytes:   guard("per-command stderr cut"),
		capacity.ComputerSnapshotElements:    guard("per-snapshot element cut"),
		capacity.ComputerDriverDownloadBytes: guard("per-download guard"),
		capacity.ComputerDriverExtractBytes:  guard("per-archive guard"),
		capacity.ComputerPersonPollMS:        guard("panel refresh interval"),
		capacity.ComputerPersonLeaseSeconds:  guard("per-panel lease"),
	}
}
