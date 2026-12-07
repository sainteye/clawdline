package observability

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/providerquota"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/workmetrics"
	"github.com/sainteye/clawdline/internal/contract"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Option configures the adapters behind the machine usage, Doctor, provider
// quota and Bot work routes.
type Option func(*Service)

// WithMachineUsage attaches the CPU, memory and process tree sampler.
func WithMachineUsage(p httptransport.MachineUsagePort) Option {
	return func(s *Service) { s.machineUsage = p }
}

// WithDoctor attaches the Doctor report builder and quota recorder.
func WithDoctor(p httptransport.DoctorPort) Option {
	return func(s *Service) { s.doctor = p }
}

// WithQuotaReader attaches this machine's plan-window reader.
func WithQuotaReader(r *limits.Reader) Option {
	return func(s *Service) { s.quotas = r }
}

// WithBotWorkMetrics attaches the Bot work report reader, opened over the
// Project assistant database once the store is bound.
func WithBotWorkMetrics(open func(*sql.DB) workmetrics.Reader) Option {
	return func(s *Service) { s.botWorkOpen = open }
}

// machineState is what the machine usage, usage report, Doctor and provider
// quota routes own.
type machineState struct {
	machineUsage httptransport.MachineUsagePort
	doctor       httptransport.DoctorPort
	doctorBusy   atomic.Bool
	quotas       *limits.Reader

	botWorkOpen   func(*sql.DB) workmetrics.Reader
	botWorkOnce   sync.Once
	botWorkReader workmetrics.Reader

	providerQuotaOnce    sync.Once
	providerQuotaService *providerquota.Service

	reclaimSummaryMu sync.Mutex
	reclaimSummaryAt time.Time
	reclaimSummary   contract.MachineReclaimSummary
	storageBreakdown storageBreakdownState

	usageOnce     sync.Once
	usage         *app.UsageLedger
	workUnitsOnce sync.Once
	workUnitRec   *app.WorkUnitRecorder
}

func (s *Service) store() *store.Store {
	if s.runtime.Store == nil {
		return nil
	}
	return s.runtime.Store()
}

func (s *Service) broker() *orchestrator.Broker {
	if s.runtime.Broker == nil {
		return nil
	}
	return s.runtime.Broker()
}

func (s *Service) machineDiskSummary() contract.MachineDiskSummary {
	if s.runtime.DiskSummary != nil {
		return s.runtime.DiskSummary()
	}
	return s.capacity.MachineDiskSummary()
}

func (s *Service) botShellState() ports.BotShellState {
	if s.runtime.BotShell == nil {
		return ""
	}
	return s.runtime.BotShell()
}

// geminiAccountQuota is the live Antigravity host's account quota reader, or
// nil when no host is running.
func (s *Service) geminiAccountQuota() func(context.Context) (*contract.SessionLimits, error) {
	if s.runtime.GeminiQuota == nil {
		return nil
	}
	return s.runtime.GeminiQuota()
}

func (s *Service) botWork() workmetrics.Reader {
	s.botWorkOnce.Do(func() {
		if st := s.store(); s.botWorkOpen != nil && st != nil {
			s.botWorkReader = s.botWorkOpen(st.ProjectAssistantReader())
		}
	})
	return s.botWorkReader
}
