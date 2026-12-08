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

func observabilityService(s *Server) daemonports.ObservabilityService {
	if s.ext == nil {
		return nil
	}
	return s.ext.observability
}

// SetConnectionHealth hands the per-boot connection-health runtime to the
// observability module. Without one it is dropped: monitoring is off.
func (s *Server) SetConnectionHealth(rt *connectionhealth.Runtime) {
	if obs := observabilityService(s); obs != nil {
		obs.SetConnectionHealth(rt)
	}
}

// ConnectionHealth is the runtime SetConnectionHealth installed, or nil.
func (s *Server) ConnectionHealth() *connectionhealth.Runtime {
	if obs := observabilityService(s); obs != nil {
		return obs.ConnectionHealth()
	}
	return nil
}

// SetConnectionHealthStore records the outcome of opening the durable store.
func (s *Server) SetConnectionHealthStore(st *healthjournal.Store, err error, opening bool) {
	if obs := observabilityService(s); obs != nil {
		obs.SetConnectionHealthStore(st, err, opening)
	}
}

// SetConnectionHealthUpload hands over the health uploader's status reader.
func (s *Server) SetConnectionHealthUpload(status func() healthupload.Status) {
	if obs := observabilityService(s); obs != nil {
		obs.SetConnectionHealthUpload(status)
	}
}

// ReleaseUpdater is the release updater on a release install, or nil.
func ReleaseUpdater(s *Server) *updater.Daemon {
	if obs := observabilityService(s); obs != nil {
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
func quotaReader(s *Server) *limits.Reader {
	if obs := observabilityService(s); obs != nil {
		return obs.QuotaReader()
	}
	fallbackQuotasOnce.Do(func() {
		home, _ := os.UserHomeDir()
		fallbackQuotas = limits.NewReader(home, nil)
	})
	return fallbackQuotas
}

func recordNativeGeminiQuota(s *Server, reading *contract.SessionLimits, err error) {
	if obs := observabilityService(s); obs != nil {
		obs.RecordNativeGeminiQuota(reading, err)
	}
}

func grokSessionLimits(s *Server, now time.Time) *contract.SessionLimits {
	if obs := observabilityService(s); obs != nil {
		return obs.GrokSessionLimits(now)
	}
	return nil
}

func geminiSessionLimits(s *Server, now time.Time) *contract.SessionLimits {
	if obs := observabilityService(s); obs != nil {
		return obs.GeminiSessionLimits(now)
	}
	return nil
}

func workUnitsWaiting(s *Server) int {
	if obs := observabilityService(s); obs != nil {
		return obs.WorkUnitsWaiting()
	}
	return 0
}

// workUnitEdge is the broker's Broker.WorkUnitEdge: it only queues.
func workUnitEdge(s *Server) func(taskID, edge, outcome string, at time.Time) {
	return func(taskID, edge, outcome string, at time.Time) {
		if obs := observabilityService(s); obs != nil {
			obs.WorkUnitEdge(taskID, edge, outcome, at)
		}
	}
}

// StartUsage runs the token ledger's reading passes in the observability module.
func (s *Server) StartUsage(ctx context.Context) {
	if obs := observabilityService(s); obs != nil {
		obs.StartUsage(ctx)
	}
}

// StartCapacity starts the observability module's background measurements.
func (s *Server) StartCapacity(ctx context.Context) {
	if obs := observabilityService(s); obs != nil {
		obs.Capacity().StartCapacity(ctx)
	}
}

// CapacityHealth contributes the observability module's verdict to open health.
func CapacityHealth(s *Server, h *contract.Health) {
	if obs := observabilityService(s); obs != nil {
		obs.Capacity().CapacityHealth(h)
	}
}

func humanInterventionCapacityReading(s *Server, open bool) capacity.Reading {
	if obs := observabilityService(s); obs != nil {
		return obs.Capacity().HumanInterventionCapacityReading(open)
	}
	return capacity.Unmeasured("the observability service is not configured")
}

func observabilityCapacityRuntime(s *Server) daemonports.ObservabilityCapacityRuntime {
	return daemonports.ObservabilityCapacityRuntime{
		LowDiskSources: func(ctx context.Context) []capacity.DiskSource {
			if read := orchestratorHooks(s).LowDiskSources; read != nil {
				return read(ctx)
			}
			return nil
		},
		OnPicturesStored: func(nudge func()) {
			if svc := s.sessionService(); svc != nil {
				svc.OnPicturesStored(nudge)
			}
		},
		Diagnostics: func(ctx context.Context, out *contract.Diagnostics) {
			populateDiagnostics(s, ctx, out)
		},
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
		ModelCatalog: func() (int, int64, int) {
			return modelCatalogUsage(s)
		},
		TranscriptPages: func(rows bool) capacity.Reading {
			return transcriptBaselinesReading(s, rows)
		},
		SessionSkills: func() capacity.Reading { return configOpsReading(configOpsHooks(s).SkillsReading)() },
		SessionLinks: func() capacity.Reading {
			return linksReading(s)
		},
		ExecutionMemo: func() (int, int64) {
			return executionMemoReading(s)
		},
		Thumbnails: func() capacity.Reading {
			if svc := s.sessionService(); svc != nil {
				return svc.ThumbnailReading()
			}
			return capacity.Unmeasured("no Session media service is attached")
		},
		BotShell: func() ports.BotShellObservation {
			return botShellObservation(s)
		},
		Devices:           func() capacity.Reading { return s.GateCapacityReading(false) },
		SecurityAudit:     func() capacity.Reading { return s.GateCapacityReading(true) },
		PushSubscriptions: func() capacity.Reading { return configOpsReading(configOpsHooks(s).PushReading)() },
		NotificationRules: func() capacity.Reading {
			return configOpsReading(configOpsHooks(s).NotificationRulesReading)()
		},
		ScreenStreams: s.ScreenEventReading,
		RouteKeys:     s.RouteKeyReading,
	}
}

func populateDiagnostics(s *Server, ctx context.Context, out *contract.Diagnostics) {
	if read := orchestratorHooks(s).BrokerDiagnostics; read != nil {
		out.Broker = read(ctx)
	}
	out.OK = out.OK && (out.Broker == nil || !out.Broker.Beat.Stalled)
	out.Platform = platformDiagnostics(s, ctx)
	out.Proposals = proposalDiagnostics(s, ctx)
	out.Terminals = terminalDiagnostics(s)
	s.Server.PopulateDiagnostics(ctx, out)
}

// BotShellState is the Bot shell environment's current state, for Doctor.
func BotShellState(s *Server) ports.BotShellState {
	return botShellObservation(s).State
}

// AntigravityAccountQuota is the live Antigravity host's account quota
// reader, or nil when no host runs.
func AntigravityAccountQuota(s *Server) func(context.Context) (*contract.SessionLimits, error) {
	host := ownedHost(s, session.AssistantAntigravity)
	if host == nil {
		return nil
	}
	return host.AccountQuota
}

// StartRefusalMetrics starts HTTP accounting and subscribes to Bot tool refusals.
func (s *Server) StartRefusalMetrics(ctx context.Context) func() {
	return s.Server.StartRefusalMetrics(ctx, func(rt *refusalmetrics.Runtime) func() {
		bots := projectAssistantRuntime(s)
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
