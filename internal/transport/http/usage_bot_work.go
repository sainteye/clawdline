package http

import (
	"database/sql"
	"net/http"
	"net/url"
	"time"

	"github.com/sainteye/clawdline/internal/app/workmetrics"
	"github.com/sainteye/clawdline/internal/contract"
)

func WithBotWorkMetrics(reader func(*sql.DB) workmetrics.Reader) Option {
	return func(s *Server) {
		s.botWorkReader = reader(s.store.ProjectAssistantReader())
	}
}

func (s *Server) botWorkMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !machineAuthed(r) {
		writeRefusal(w, http.StatusForbidden, "work_metrics_local_only", "Use the local Clawdline CLI to read Bot work metrics.")
		return
	}
	now := time.Now().UTC()
	query, queryErr := url.ParseQuery(r.URL.RawQuery)
	window, err := workmetrics.ParseWindow(query, now)
	if queryErr != nil || err != nil {
		writeRefusal(w, http.StatusBadRequest, "bad_work_metrics_window", "Use positive days or a valid RFC 3339 time range ending at or before now.")
		return
	}
	if s.botWorkReader == nil {
		writeRefusal(w, http.StatusServiceUnavailable, "work_metrics_unavailable", "The retained Bot work records could not be read.")
		return
	}
	var update contract.UpdateStatus
	if updater := s.ReleaseUpdater(); updater != nil {
		update = updater.Status()
	}
	report, err := s.botWorkReader(r.Context(), window, now, update)
	if err != nil {
		writeRefusal(w, http.StatusServiceUnavailable, "work_metrics_unavailable", "The retained Bot work records could not be read.")
		return
	}
	writeJSON(w, report)
}
