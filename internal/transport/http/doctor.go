package http

import (
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func (s *Server) recordDoctorQuota(snapshot any) {
	if s.doctor != nil {
		s.doctor.RecordQuota(snapshot)
	}
}

func (s *Server) doctorReading(bytes bool) capacity.Reading {
	if s.doctor == nil {
		return capacity.Reading{Known: true}
	}
	return s.doctor.Reading(bytes)
}

func (s *Server) doctorReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Doctor reports are read with GET.")
		return
	}
	if s.doctor == nil {
		writeRefusal(w, http.StatusNotImplemented, "not_implemented", "Doctor reporting is not wired on this server.")
		return
	}
	// Version probes cannot accumulate behind repeated presses or slow CLIs.
	if !s.doctorBusy.CompareAndSwap(false, true) {
		writeRefusal(w, http.StatusConflict, "doctor_busy", "A Doctor check is already running. Wait for it to finish.")
		return
	}
	defer s.doctorBusy.Store(false)
	snapshot := s.providerQuotaReader().Inspect(time.Now())
	b, err := s.doctor.BuildReport(r.Context(), s.version, snapshot, s.botShellObservation().State)
	if err != nil {
		if errors.Is(err, ErrDoctorReportTooLarge) {
			writeRefusal(w, http.StatusInternalServerError, "doctor_report_too_large", "The Doctor report exceeded its safe export limit.")
			return
		}
		writeRefusal(w, http.StatusInternalServerError, "doctor_report_too_large", "The Doctor report exceeded its safe export limit.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}
