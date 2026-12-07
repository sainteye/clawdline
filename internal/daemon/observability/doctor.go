package observability

import (
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func (s *Service) recordDoctorQuota(snapshot any) {
	if s.doctor != nil {
		s.doctor.RecordQuota(snapshot)
	}
}

// DoctorReading is the doctor capacity row: its recorded quota transitions, or
// their bytes.
func (s *Service) DoctorReading(bytes bool) capacity.Reading {
	if s.doctor == nil {
		return capacity.Unmeasured("doctor recorder is not configured")
	}
	return s.doctor.Reading(bytes)
}

// DoctorChecksReading is the diagnostics.doctor_checks capacity row: whether a
// Doctor check is running now.
func (s *Service) DoctorChecksReading() capacity.Reading {
	var used int64
	if s.doctorBusy.Load() {
		used = 1
	}
	return capacity.Reading{Known: true, Used: used, Note: "active Doctor check"}
}

func (s *Service) doctorReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Doctor reports are read with GET.")
		return
	}
	if s.doctor == nil {
		httptransport.WriteRawRefusal(w, http.StatusServiceUnavailable, "doctor_report_too_large", "Doctor reporting is not wired on this server.")
		return
	}
	// Version probes cannot accumulate behind repeated presses or slow CLIs.
	if !s.doctorBusy.CompareAndSwap(false, true) {
		httptransport.WriteRefusal(w, http.StatusConflict, "doctor_busy", "A Doctor check is already running. Wait for it to finish.")
		return
	}
	defer s.doctorBusy.Store(false)
	snapshot := s.providerQuotaReader().Inspect(time.Now())
	b, err := s.doctor.BuildReport(r.Context(), s.version(), snapshot, s.botShellState())
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusInternalServerError, "doctor_report_too_large", "The Doctor report exceeded its safe export limit.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}
