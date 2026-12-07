package observability

import (
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"net/http"
	"net/url"
	"time"

	"github.com/sainteye/clawdline/internal/app/workmetrics"
	"github.com/sainteye/clawdline/internal/contract"
)

func (s *Service) botWorkMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "work_metrics_local_only", "Use the local Clawdline CLI to read Bot work metrics.")
		return
	}
	now := time.Now().UTC()
	query, queryErr := url.ParseQuery(r.URL.RawQuery)
	window, err := workmetrics.ParseWindow(query, now)
	if queryErr != nil || err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_work_metrics_window", "Use positive days or a valid RFC 3339 time range ending at or before now.")
		return
	}
	reader := s.botWork()
	if reader == nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "work_metrics_unavailable", "The retained Bot work records could not be read.")
		return
	}
	var update contract.UpdateStatus
	if updater := s.ReleaseUpdater(); updater != nil {
		update = updater.Status()
	}
	report, err := reader(r.Context(), window, now, update)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "work_metrics_unavailable", "The retained Bot work records could not be read.")
		return
	}
	httptransport.WriteJSON(w, report)
}
