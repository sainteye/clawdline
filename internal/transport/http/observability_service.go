package http

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/healthjournal"
	"github.com/sainteye/clawdline/internal/adapters/healthupload"
	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/providerquota"
	"github.com/sainteye/clawdline/internal/adapters/release/updater"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// ObservabilityService is the daemon's diagnostics module
// (internal/daemon/observability): it owns the update check and the
// connection-health state that the CLI and the core transport still reach
// through Server.
type ObservabilityService interface {
	SetConnectionHealth(*connectionhealth.Runtime)
	ConnectionHealth() *connectionhealth.Runtime
	SetConnectionHealthStore(*healthjournal.Store, error, bool)
	SetConnectionHealthUpload(func() healthupload.Status)
	ConnectionHealthCapacityMeasures() map[string]func() capacity.Reading
	ReleaseUpdater() *updater.Daemon
	RunUpdateCheck(context.Context)
	ObservabilityUsage
}

// WithObservabilityService attaches the diagnostics module so Server can
// delegate the connection-health setters and the release updater to it.
func WithObservabilityService(svc ObservabilityService) Option {
	return func(s *Server) {
		if svc != nil {
			s.ensureExt().observability = svc
		}
	}
}

func (s *Server) observabilityService() ObservabilityService {
	if s.ext == nil {
		return nil
	}
	return s.ext.observability
}

// SetConnectionHealth hands the per-boot connection-health runtime to the
// observability module. Without one it is dropped: monitoring is off.
func (s *Server) SetConnectionHealth(rt *connectionhealth.Runtime) {
	if obs := s.observabilityService(); obs != nil {
		obs.SetConnectionHealth(rt)
	}
}

// ConnectionHealth is the runtime SetConnectionHealth installed, or nil.
func (s *Server) ConnectionHealth() *connectionhealth.Runtime {
	if obs := s.observabilityService(); obs != nil {
		return obs.ConnectionHealth()
	}
	return nil
}

// SetConnectionHealthStore records the outcome of opening the durable store.
func (s *Server) SetConnectionHealthStore(st *healthjournal.Store, err error, opening bool) {
	if obs := s.observabilityService(); obs != nil {
		obs.SetConnectionHealthStore(st, err, opening)
	}
}

// SetConnectionHealthUpload hands over the health uploader's status reader.
func (s *Server) SetConnectionHealthUpload(status func() healthupload.Status) {
	if obs := s.observabilityService(); obs != nil {
		obs.SetConnectionHealthUpload(status)
	}
}

// ReleaseUpdater is the release updater on a release install, or nil.
func (s *Server) ReleaseUpdater() *updater.Daemon {
	if obs := s.observabilityService(); obs != nil {
		return obs.ReleaseUpdater()
	}
	return nil
}

// ObservabilityUsage is what the core transport still reads from the
// machine usage, token ledger, Doctor and provider quota owners in the
// observability module.
type ObservabilityUsage interface {
	QuotaReader() *limits.Reader
	ProviderQuotas() *providerquota.Service
	RecordNativeGeminiQuota(*contract.SessionLimits, error)
	GrokSessionLimits(time.Time) *contract.SessionLimits
	GeminiSessionLimits(time.Time) *contract.SessionLimits
	DoctorReading(bytes bool) capacity.Reading
	DoctorChecksReading() capacity.Reading
	ReclaimSummaryReading() capacity.Reading
	WorkUnitsWaiting() int
	WorkUnitEdge(taskID, edge, outcome string, at time.Time)
	UsageDiagnostics() *contract.UsageDiagnostics
	StartUsage(context.Context)
}

var (
	fallbackQuotasOnce sync.Once
	fallbackQuotas     *limits.Reader
)

// quotaReader is the observability module's plan-window reader. A Server
// built in tests without that module reads a process-local reader that
// makes no external CLI probes.
func (s *Server) quotaReader() *limits.Reader {
	if obs := s.observabilityService(); obs != nil {
		return obs.QuotaReader()
	}
	fallbackQuotasOnce.Do(func() {
		home, _ := os.UserHomeDir()
		fallbackQuotas = limits.NewReader(home, nil)
	})
	return fallbackQuotas
}

func (s *Server) recordNativeGeminiQuota(reading *contract.SessionLimits, err error) {
	if obs := s.observabilityService(); obs != nil {
		obs.RecordNativeGeminiQuota(reading, err)
	}
}

func (s *Server) grokSessionLimits(now time.Time) *contract.SessionLimits {
	if obs := s.observabilityService(); obs != nil {
		return obs.GrokSessionLimits(now)
	}
	return nil
}

func (s *Server) geminiSessionLimits(now time.Time) *contract.SessionLimits {
	if obs := s.observabilityService(); obs != nil {
		return obs.GeminiSessionLimits(now)
	}
	return nil
}

func (s *Server) providerQuotaReading() capacity.Reading {
	if obs := s.observabilityService(); obs != nil {
		return obs.ProviderQuotas().Reading()
	}
	return capacity.Unmeasured("the provider quota service is not configured")
}

func (s *Server) doctorReading(bytes bool) capacity.Reading {
	if obs := s.observabilityService(); obs != nil {
		return obs.DoctorReading(bytes)
	}
	return capacity.Unmeasured("doctor recorder is not configured")
}

func (s *Server) doctorChecksReading() capacity.Reading {
	if obs := s.observabilityService(); obs != nil {
		return obs.DoctorChecksReading()
	}
	return capacity.Reading{Known: true, Note: "active Doctor check"}
}

func (s *Server) reclaimSummaryReading() capacity.Reading {
	if obs := s.observabilityService(); obs != nil {
		return obs.ReclaimSummaryReading()
	}
	return capacity.Reading{Known: true, Note: "no grouped reclaim reading yet"}
}

func (s *Server) workUnitsWaiting() int {
	if obs := s.observabilityService(); obs != nil {
		return obs.WorkUnitsWaiting()
	}
	return 0
}

// workUnitEdge is the broker's Broker.WorkUnitEdge: it only queues.
func (s *Server) workUnitEdge() func(taskID, edge, outcome string, at time.Time) {
	return func(taskID, edge, outcome string, at time.Time) {
		if obs := s.observabilityService(); obs != nil {
			obs.WorkUnitEdge(taskID, edge, outcome, at)
		}
	}
}

// usageDiagnostics is /v1/diagnostics.usage: the reading loop's own account.
func (s *Server) usageDiagnostics() *contract.UsageDiagnostics {
	if obs := s.observabilityService(); obs != nil {
		return obs.UsageDiagnostics()
	}
	return nil
}

// StartUsage runs the token ledger's reading passes in the observability module.
func (s *Server) StartUsage(ctx context.Context) {
	if obs := s.observabilityService(); obs != nil {
		obs.StartUsage(ctx)
	}
}

// MachineDiskSummary uses the capacity beat's existing statfs reading. An
// absent or stalled reading is unknown; zero free bytes is a known result.
func (s *Server) MachineDiskSummary() contract.MachineDiskSummary {
	b := s.capacity()
	_, stalled := b.verdict(time.Now())
	b.mu.Lock()
	defer b.mu.Unlock()
	return machineDiskFromCapacity(b.rows, b.at, stalled)
}

func machineDiskFromCapacity(rows []capacity.Status, at time.Time, stalled bool) contract.MachineDiskSummary {
	out := contract.MachineDiskSummary{}
	if stalled || at.IsZero() {
		return out
	}
	out.At = at.Unix()
	for _, row := range rows {
		if row.Entry.Name == capacity.StoreDB && row.Reading.Known && row.Reading.HasDiskFree {
			out.Known = true
			out.FreeBytes = row.Reading.DiskFree
			break
		}
	}
	return out
}

// BotShellState is the Bot shell environment's current state, for Doctor.
func (s *Server) BotShellState() ports.BotShellState { return s.botShellObservation().State }

// AntigravityAccountQuota is the live Antigravity host's account quota
// reader, or nil when no host runs.
func (s *Server) AntigravityAccountQuota() func(context.Context) (*contract.SessionLimits, error) {
	host := s.ownedHost(session.AssistantAntigravity)
	if host == nil {
		return nil
	}
	return host.AccountQuota
}
