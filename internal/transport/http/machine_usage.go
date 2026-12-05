package http

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"
)

// machineUsageRoute is GET /v1/machine/usage: the dashboard the session counts
// open (web/console/src/machine/). This machine's CPU and memory now, each
// session's process share, and the cached disk and reclaim summary.
//
// Like /v1/capacity it is for any paired device and says nothing about where
// this daemon keeps its state; Clawdline Cloud carries it as `machine-usage`.
// It reads the session list's held reading rather than scanning again, because
// the dashboard is opened exactly when the machine can least afford a scan.
func (s *Server) machineUsageRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "The machine's usage is read with GET.")
		return
	}
	if s.machineUsage == nil {
		writeRefusal(w, http.StatusNotImplemented, "machine_usage_unsupported", ErrMachineUsageUnsupported.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	roots := []MachineUsageRoot{{Key: "daemon", PID: os.Getpid(), IsDaemon: true}}
	for _, item := range s.reading(ctx).Sessions {
		// Only assistant sessions are rows, as on the session list.
		if item.Assistant == "" || item.PID <= 0 {
			continue
		}
		roots = append(roots, MachineUsageRoot{
			Key:       "session:" + item.ID,
			PID:       item.PID,
			ID:        item.ID,
			Label:     item.Label,
			Assistant: string(item.Assistant),
			TTY:       item.TTY,
		})
	}

	out, err := s.machineUsage.Sample(ctx, roots)
	switch {
	case errors.Is(err, ErrMachineUsageUnsupported):
		writeRefusal(w, http.StatusNotImplemented, "machine_usage_unsupported", err.Error())
		return
	case err != nil:
		writeRawRefusal(w, http.StatusServiceUnavailable, "machine_usage_unreadable", err.Error())
		return
	}
	disk := s.machineDiskSummary()
	reclaim := s.machineReclaimSummary(ctx)
	out.Disk, out.Reclaim = &disk, &reclaim
	writeJSON(w, out)
}
