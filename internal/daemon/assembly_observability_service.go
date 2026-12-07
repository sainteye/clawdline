package daemon

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/healthjournal"
	"github.com/sainteye/clawdline/internal/adapters/healthupload"
	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/release/updater"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func (part *machineAssembly) observabilityService() daemonports.ObservabilityService {
	s := part.server
	if s.ext == nil {
		return nil
	}
	return s.ext.observability
}

// SetConnectionHealth hands the per-boot connection-health runtime to the
// observability module. Without one it is dropped: monitoring is off.
func (part *machineAssembly) SetConnectionHealth(rt *connectionhealth.Runtime) {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		obs.SetConnectionHealth(rt)
	}
}

// ConnectionHealth is the runtime SetConnectionHealth installed, or nil.
func (part *machineAssembly) ConnectionHealth() *connectionhealth.Runtime {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		return obs.ConnectionHealth()
	}
	return nil
}

// SetConnectionHealthStore records the outcome of opening the durable store.
func (part *machineAssembly) SetConnectionHealthStore(st *healthjournal.Store, err error, opening bool) {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		obs.SetConnectionHealthStore(st, err, opening)
	}
}

// SetConnectionHealthUpload hands over the health uploader's status reader.
func (part *machineAssembly) SetConnectionHealthUpload(status func() healthupload.Status) {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		obs.SetConnectionHealthUpload(status)
	}
}

// ReleaseUpdater is the release updater on a release install, or nil.
func (part *machineAssembly) ReleaseUpdater() *updater.Daemon {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		return obs.ReleaseUpdater()
	}
	return nil
}

var (
	fallbackQuotasOnce sync.Once
	fallbackQuotas     *limits.Reader
)

// quotaReader is the observability module's plan-window reader. A Server
// built in tests without that module reads a process-local reader that
// makes no external CLI probes.
func (part *machineAssembly) quotaReader() *limits.Reader {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		return obs.QuotaReader()
	}
	fallbackQuotasOnce.Do(func() {
		home, _ := os.UserHomeDir()
		fallbackQuotas = limits.NewReader(home, nil)
	})
	return fallbackQuotas
}

func (part *machineAssembly) recordNativeGeminiQuota(reading *contract.SessionLimits, err error) {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		obs.RecordNativeGeminiQuota(reading, err)
	}
}

func (part *machineAssembly) grokSessionLimits(now time.Time) *contract.SessionLimits {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		return obs.GrokSessionLimits(now)
	}
	return nil
}

func (part *machineAssembly) geminiSessionLimits(now time.Time) *contract.SessionLimits {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		return obs.GeminiSessionLimits(now)
	}
	return nil
}

func (part *machineAssembly) workUnitsWaiting() int {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		return obs.WorkUnitsWaiting()
	}
	return 0
}

// workUnitEdge is the broker's Broker.WorkUnitEdge: it only queues.
func (part *machineAssembly) workUnitEdge() func(taskID, edge, outcome string, at time.Time) {
	s := part.server
	return func(taskID, edge, outcome string, at time.Time) {
		if obs := s.observabilityService(); obs != nil {
			obs.WorkUnitEdge(taskID, edge, outcome, at)
		}
	}
}

// StartUsage runs the token ledger's reading passes in the observability module.
func (part *machineAssembly) StartUsage(ctx context.Context) {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		obs.StartUsage(ctx)
	}
}

// StartCapacity starts the observability module's background measurements.
func (part *machineAssembly) StartCapacity(ctx context.Context) {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		obs.Capacity().StartCapacity(ctx)
	}
}

// CapacityHealth contributes the observability module's verdict to open health.
func (part *machineAssembly) CapacityHealth(h *contract.Health) {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		obs.Capacity().CapacityHealth(h)
	}
}

func (part *machineAssembly) humanInterventionCapacityReading(open bool) capacity.Reading {
	s := part.server
	if obs := s.observabilityService(); obs != nil {
		return obs.Capacity().HumanInterventionCapacityReading(open)
	}
	return capacity.Unmeasured("the observability service is not configured")
}

func (part *machineAssembly) observabilityCapacityRuntime() daemonports.ObservabilityCapacityRuntime {
	s := part.server
	return daemonports.ObservabilityCapacityRuntime{
		LowDiskSources: func(ctx context.Context) []capacity.DiskSource {
			if read := s.orchestratorHooks().LowDiskSources; read != nil {
				return read(ctx)
			}
			return nil
		},
		OnPicturesStored: func(nudge func()) {
			if svc := s.sessionService(); svc != nil {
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
			if svc := s.sessionService(); svc != nil {
				return svc.ThumbnailReading()
			}
			return capacity.Unmeasured("no Session media service is attached")
		},
		BotShell:          s.botShellObservation,
		Devices:           func() capacity.Reading { return s.GateCapacityReading(false) },
		SecurityAudit:     func() capacity.Reading { return s.GateCapacityReading(true) },
		PushSubscriptions: func() capacity.Reading { return configOpsReading(s.configOpsHooks().PushReading)() },
		NotificationRules: func() capacity.Reading {
			return configOpsReading(s.configOpsHooks().NotificationRulesReading)()
		},
		ScreenStreams: s.ScreenEventReading,
		RouteKeys:     s.RouteKeyReading,
	}
}

func (part *machineAssembly) populateDiagnostics(ctx context.Context, out *contract.Diagnostics) {
	s := part.server
	if read := s.orchestratorHooks().BrokerDiagnostics; read != nil {
		out.Broker = read(ctx)
	}
	out.OK = out.OK && (out.Broker == nil || !out.Broker.Beat.Stalled)
	out.Platform = s.platformDiagnostics(ctx)
	out.Proposals = s.proposalDiagnostics(ctx)
	out.Terminals = terminalDiagnostics(s)
	s.Server.PopulateDiagnostics(ctx, out)
}

// BotShellState is the Bot shell environment's current state, for Doctor.
func (part *machineAssembly) BotShellState() ports.BotShellState {
	s := part.server
	return s.botShellObservation().State
}

// AntigravityAccountQuota is the live Antigravity host's account quota
// reader, or nil when no host runs.
func (part *machineAssembly) AntigravityAccountQuota() func(context.Context) (*contract.SessionLimits, error) {
	s := part.server
	host := s.ownedHost(session.AssistantAntigravity)
	if host == nil {
		return nil
	}
	return host.AccountQuota
}

// StartRefusalMetrics starts HTTP accounting and subscribes to Bot tool refusals.
func (s *Server) StartRefusalMetrics(ctx context.Context) func() {
	return s.Server.StartRefusalMetrics(ctx, func(rt *refusalmetrics.Runtime) func() {
		bots := s.projectAssistantRuntime()
		if bots == nil {
			return func() {}
		}
		return bots.RegisterToolRefusalObserver(func(botID, tool, code, field string) {
			rt.Record(refusalmetrics.Event{
				Source: refusalmetrics.SourceBotTool, Code: code, Target: tool,
				Caller: "bot", Rule: field, Subject: botID,
			})
		})
	})
}
