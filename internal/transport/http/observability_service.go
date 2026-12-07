package http

import (
	"context"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/healthjournal"
	"github.com/sainteye/clawdline/internal/adapters/healthupload"
	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/release/updater"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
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
	Capacity() ObservabilityCapacity
	WithCapacityArea(string, func() map[string]func() capacity.Reading)
	SetConnectionHealth(*connectionhealth.Runtime)
	ConnectionHealth() *connectionhealth.Runtime
	SetConnectionHealthStore(*healthjournal.Store, error, bool)
	SetConnectionHealthUpload(func() healthupload.Status)
	ReleaseUpdater() *updater.Daemon
	RunUpdateCheck(context.Context)
	ObservabilityUsage
}

// ObservabilityCapacity is the capacity sampler interface the core needs.
type ObservabilityCapacity interface {
	BindRuntime(ObservabilityCapacityRuntime)
	StartCapacity(context.Context)
	CapacityHealth(*contract.Health)
	HumanInterventionCapacityReading(bool) capacity.Reading
}

// WithObservabilityService attaches the diagnostics module so Server can
// delegate the connection-health setters and the release updater to it.
func WithObservabilityService(svc ObservabilityService) Option {
	return func(s *Server) {
		if svc != nil {
			s.ensureExt().observability = svc
			svc.Capacity().BindRuntime(s.observabilityCapacityRuntime())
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
	RecordNativeGeminiQuota(*contract.SessionLimits, error)
	GrokSessionLimits(time.Time) *contract.SessionLimits
	GeminiSessionLimits(time.Time) *contract.SessionLimits
	WorkUnitsWaiting() int
	WorkUnitEdge(taskID, edge, outcome string, at time.Time)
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

// StartUsage runs the token ledger's reading passes in the observability module.
func (s *Server) StartUsage(ctx context.Context) {
	if obs := s.observabilityService(); obs != nil {
		obs.StartUsage(ctx)
	}
}

// StartCapacity starts the observability module's background measurements.
func (s *Server) StartCapacity(ctx context.Context) {
	if obs := s.observabilityService(); obs != nil {
		obs.Capacity().StartCapacity(ctx)
	}
}

// CapacityHealth contributes the observability module's verdict to open health.
func (s *Server) CapacityHealth(h *contract.Health) {
	if obs := s.observabilityService(); obs != nil {
		obs.Capacity().CapacityHealth(h)
	}
}

func (s *Server) humanInterventionCapacityReading(open bool) capacity.Reading {
	if obs := s.observabilityService(); obs != nil {
		return obs.Capacity().HumanInterventionCapacityReading(open)
	}
	return capacity.Unmeasured("the observability service is not configured")
}

// capacityOverrides is the register resolved against CLAWDLINE_NEXT_CAPACITY,
// once per process: every adapter that enforces a row's limit and the beat
// that measures it read the same numbers.
var capacityOverrides = sync.OnceValues(func() ([]capacity.Resolved, []string) {
	resolved, problems := capacity.Resolve(capacity.Register(), os.Getenv(capacity.OverrideEnv))
	for _, p := range problems {
		log.Printf("capacity: %s refused: %s", capacity.OverrideEnv, p)
	}
	for _, r := range resolved {
		if r.Overridden {
			// Said once, where a person reading why something filled early
			// will look: this limit is lower than the one the register ships.
			log.Printf("capacity: %s is overridden to %d %s (default %d)", r.Entry.Name, r.Limit, r.Entry.Unit, r.Entry.Limit)
		}
	}
	return resolved, problems
})

// CapacityLimit is the limit this process runs a registered row at: the
// register's default, or lower when CLAWDLINE_NEXT_CAPACITY says so.
func CapacityLimit(name string) int64 {
	resolved, _ := ResolvedCapacity()
	return capacity.Limit(resolved, name)
}

// ResolvedCapacity is the shared effective register for enforcement and sampling.
func ResolvedCapacity() ([]capacity.Resolved, []string) { return capacityOverrides() }

func noteReading(note string) func() capacity.Reading {
	return func() capacity.Reading { return capacity.Reading{Known: true, Note: note} }
}

func countedCapacityReading(n int64, err error, note string) capacity.Reading {
	if err != nil {
		return capacity.Unmeasured(err.Error())
	}
	return capacity.Reading{Known: true, Used: n, Note: note}
}

func brokerNoticeCountsWire(counts store.NoticeCounts, now time.Time) contract.BrokerNoticeCounts {
	wire := contract.BrokerNoticeCounts{
		Pending: int64(counts.Pending), Delivered: int64(counts.Delivered),
		DeadLetter: int64(counts.DeadLetter), Acknowledged: int64(counts.Acknowledged),
		DeadLetterDelivery: &contract.BrokerDeadLetterDelivery{
			Delivered:  int64(counts.DeadLetterDelivered),
			Unrecorded: int64(counts.DeadLetter - counts.DeadLetterDelivered),
		},
	}
	if !counts.OldestPending.IsZero() {
		wire.OldestOpenSeconds = int64(now.Sub(counts.OldestPending) / time.Second)
	}
	return wire
}

// ObservabilityCapacityRuntime supplies observability with readings and events
// owned by the HTTP gate, request accounting and other modules.
type ObservabilityCapacityRuntime struct {
	LowDiskSources   func(context.Context) []capacity.DiskSource
	OnPicturesStored func(func())
	Diagnostics      func(context.Context, *contract.Diagnostics)

	Inventory        func() *app.Inventory
	InventoryReading func() *app.InventoryReading
	BackgroundAgents func() capacity.Reading
	ModelCatalog     func() (int, int64, int)
	TranscriptPages  func(bool) capacity.Reading
	SessionSkills    func() capacity.Reading
	SessionLinks     func() capacity.Reading
	ExecutionMemo    func() (int, int64)
	Thumbnails       func() capacity.Reading

	BotShell          func() ports.BotShellObservation
	Devices           func() capacity.Reading
	SecurityAudit     func() capacity.Reading
	PushSubscriptions func() capacity.Reading
	NotificationRules func() capacity.Reading
	ScreenStreams     func() capacity.Reading
	RouteKeys         func() capacity.Reading
}

func (s *Server) observabilityCapacityRuntime() ObservabilityCapacityRuntime {
	return ObservabilityCapacityRuntime{
		LowDiskSources: func(ctx context.Context) []capacity.DiskSource {
			if read := s.orchestratorHooks().LowDiskSources; read != nil {
				return read(ctx)
			}
			return nil
		},
		OnPicturesStored: func(nudge func()) {
			if svc := sessionService(s); svc != nil {
				svc.OnPicturesStored(nudge)
			}
		},
		Diagnostics: s.populateDiagnostics,
		Inventory: func() *app.Inventory {
			if s.SessionProviders == nil {
				return nil
			}
			return s.Inventory()
		},
		InventoryReading: func() *app.InventoryReading {
			if s.SessionProviders == nil {
				return nil
			}
			return s.ReadingSource()
		},
		BackgroundAgents: func() capacity.Reading {
			if s.agents == nil {
				return capacity.Unmeasured("this server keeps no background-work cache")
			}
			return s.agents.Reading()
		},
		ModelCatalog: s.modelCatalogUsage, TranscriptPages: s.transcriptBaselinesReading,
		SessionSkills: func() capacity.Reading { return configOpsReading(s.configOpsHooks().SkillsReading)() },
		SessionLinks:  s.linksReading, ExecutionMemo: s.executionMemoReading,
		Thumbnails: func() capacity.Reading {
			if svc := sessionService(s); svc != nil {
				return svc.ThumbnailReading()
			}
			return capacity.Unmeasured("no Session media service is attached")
		},
		BotShell:          s.botShellObservation,
		Devices:           func() capacity.Reading { return s.gateCapacityReading(false) },
		SecurityAudit:     func() capacity.Reading { return s.gateCapacityReading(true) },
		PushSubscriptions: func() capacity.Reading { return configOpsReading(s.configOpsHooks().PushReading)() },
		NotificationRules: func() capacity.Reading {
			return configOpsReading(s.configOpsHooks().NotificationRulesReading)()
		},
		ScreenStreams: func() capacity.Reading {
			if s.screenBus == nil {
				return capacity.Unmeasured("this server publishes no event stream")
			}
			return s.screenBus.reading()
		},
		RouteKeys: func() capacity.Reading { return s.routeStatsTable().keys() },
	}
}

func (s *Server) gateCapacityReading(audit bool) capacity.Reading {
	g := s.gate()
	if g.files == nil {
		return capacity.Unmeasured(fmt.Sprint(g.err))
	}
	if audit {
		return g.files.AuditReading()
	}
	return g.files.DevicesReading()
}

func (s *Server) populateDiagnostics(ctx context.Context, out *contract.Diagnostics) {
	if read := s.orchestratorHooks().BrokerDiagnostics; read != nil {
		out.Broker = read(ctx)
	}
	out.OK = out.OK && (out.Broker == nil || !out.Broker.Beat.Stalled)
	out.Console = consoleReading(WebRoot())
	out.Platform = s.platformDiagnostics(ctx)
	out.Proposals = s.proposalDiagnostics(ctx)
	out.Routes = s.routeStatsTable().reading()
	out.Terminals = terminalDiagnostics(s)
	out.ServedBy = servedBy
	out.Port = int64(s.cfg.Port)
	if s.ext != nil {
		for _, fn := range s.ext.diagnosticsHooks {
			fn(ctx, out)
		}
	}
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
