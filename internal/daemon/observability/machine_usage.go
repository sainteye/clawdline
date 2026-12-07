package observability

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// machineUsageRoute is GET /v1/machine/usage: the dashboard the session counts
// open (web/console/src/machine/). This machine's CPU and memory now, each
// session's process share, and the cached disk and reclaim summary.
//
// Like /v1/capacity it is for any paired device and says nothing about where
// this daemon keeps its state; Clawdline Cloud carries it as `machine-usage`.
// It reads the session list's held reading rather than scanning again, because
// the dashboard is opened exactly when the machine can least afford a scan.
func (s *Service) machineUsageRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "The machine's usage is read with GET.")
		return
	}
	if s.machineUsage == nil {
		httptransport.WriteRefusal(w, http.StatusNotImplemented, "machine_usage_unsupported", daemonports.ErrMachineUsageUnsupported.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	roots := []daemonports.MachineUsageRoot{{Key: "daemon", PID: os.Getpid(), IsDaemon: true}}
	for _, item := range s.inventory(ctx).Sessions {
		// Only assistant sessions are rows, as on the session list.
		if item.Assistant == "" || item.PID <= 0 {
			continue
		}
		roots = append(roots, daemonports.MachineUsageRoot{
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
	case errors.Is(err, daemonports.ErrMachineUsageUnsupported):
		httptransport.WriteRefusal(w, http.StatusNotImplemented, "machine_usage_unsupported", err.Error())
		return
	case err != nil:
		httptransport.WriteRawRefusal(w, http.StatusServiceUnavailable, "machine_usage_unreadable", err.Error())
		return
	}
	disk := s.machineDiskSummary()
	reclaim := s.machineReclaimSummary(ctx)
	out.Disk, out.Reclaim = &disk, &reclaim
	httptransport.WriteJSON(w, out)
}
