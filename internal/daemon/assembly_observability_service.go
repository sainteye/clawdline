package daemon

import (
	"context"
	"os"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/healthjournal"
	"github.com/sainteye/clawdline/internal/adapters/healthupload"
	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/release/updater"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// SetConnectionHealth hands the per-boot connection-health runtime to the
// observability module. Without one it is dropped: monitoring is off.
func (s *Server) SetConnectionHealth(rt *connectionhealth.Runtime) {
	if s.ext != nil && s.ext.observability != nil {
		s.ext.observability.SetConnectionHealth(rt)
	}
}

// ConnectionHealth is the runtime SetConnectionHealth installed, or nil.
func (s *Server) ConnectionHealth() *connectionhealth.Runtime {
	if s.ext != nil && s.ext.observability != nil {
		return s.ext.observability.ConnectionHealth()
	}
	return nil
}

// SetConnectionHealthStore records the outcome of opening the durable store.
func (s *Server) SetConnectionHealthStore(st *healthjournal.Store, err error, opening bool) {
	if s.ext != nil && s.ext.observability != nil {
		s.ext.observability.SetConnectionHealthStore(st, err, opening)
	}
}

// SetConnectionHealthUpload hands over the health uploader's status reader.
func (s *Server) SetConnectionHealthUpload(status func() healthupload.Status) {
	if s.ext != nil && s.ext.observability != nil {
		s.ext.observability.SetConnectionHealthUpload(status)
	}
}

func (a *integrationsAssembly) releaseUpdater() *updater.Daemon {
	if a.ext != nil && a.ext.observability != nil {
		return a.ext.observability.ReleaseUpdater()
	}
	return nil
}

func (a *integrationsAssembly) releaseStatus() contract.UpdateStatus {
	if updater := a.releaseUpdater(); updater != nil {
		return updater.Status()
	}
	return contract.UpdateStatus{}
}

var (
	fallbackQuotasOnce sync.Once
	fallbackQuotas     *limits.Reader
)

// quotaReader is the observability module's plan-window reader. A Server
// built in tests without that module reads a process-local reader that
// makes no external CLI probes.
func (a *integrationsAssembly) quotaReader() *limits.Reader {
	if a.ext != nil && a.ext.observability != nil {
		return a.ext.observability.QuotaReader()
	}
	fallbackQuotasOnce.Do(func() {
		home, _ := os.UserHomeDir()
		fallbackQuotas = limits.NewReader(home, nil)
	})
	return fallbackQuotas
}

// StartUsage runs the token ledger's reading passes in the observability module.
func (s *Server) StartUsage(ctx context.Context) {
	if s.ext != nil && s.ext.observability != nil {
		s.ext.observability.StartUsage(ctx)
	}
}

// StartCapacity starts the observability module's background measurements.
func (s *Server) StartCapacity(ctx context.Context) {
	if s.ext != nil && s.ext.observability != nil {
		s.ext.observability.Capacity().StartCapacity(ctx)
	}
}

func (a *integrationsAssembly) capacityHealth(h *contract.Health) {
	if a.ext != nil && a.ext.observability != nil {
		a.ext.observability.Capacity().CapacityHealth(h)
	}
}

func (a *integrationsAssembly) observabilityCapacityRuntime() daemonports.ObservabilityCapacityRuntime {
	httpSrv := a.host.httpServer()
	return daemonports.ObservabilityCapacityRuntime{
		LowDiskSources: func(ctx context.Context) []capacity.DiskSource {
			if a.ext != nil && a.ext.orchestrator.LowDiskSources != nil {
				return a.ext.orchestrator.LowDiskSources(ctx)
			}
			return nil
		},
		OnPicturesStored: func(nudge func()) {
			if svc := a.sessions.service(); svc != nil {
				svc.OnPicturesStored(nudge)
			}
		},
		Diagnostics: a.populateDiagnostics,
		Inventory: func() *app.Inventory {
			if providers := a.host.sessionProviders(); providers != nil {
				return providers.Inventory()
			}
			return nil
		},
		InventoryReading: func() *app.InventoryReading {
			if providers := a.host.sessionProviders(); providers != nil {
				return providers.ReadingSource()
			}
			return nil
		},
		BackgroundAgents: func() capacity.Reading {
			if agents := a.host.subagents(); agents != nil {
				return agents.Reading()
			}
			return capacity.Unmeasured("this server keeps no background-work cache")
		},
		ModelCatalog: func() (int, int64, int) {
			if a.ext != nil && a.ext.configOps.ModelCatalogUsage != nil {
				return a.ext.configOps.ModelCatalogUsage()
			}
			return 0, 0, 0
		},
		TranscriptPages: func(rows bool) capacity.Reading {
			if svc := a.sessions.service(); svc != nil {
				return svc.TranscriptBaselinesReading(rows)
			}
			return capacity.Unmeasured("no Session media service is attached")
		},
		SessionSkills: func() capacity.Reading {
			if a.ext == nil {
				return configOpsReading(nil)()
			}
			return configOpsReading(a.ext.configOps.SkillsReading)()
		},
		SessionLinks: func() capacity.Reading {
			if a.ext != nil && a.ext.projectsOps != nil {
				return a.ext.projectsOps.LinksReading()
			}
			return capacity.Reading{Known: true, Note: "nothing has asked where a project can be opened"}
		},
		ExecutionMemo: a.lifecycle.executionMemoReading,
		Thumbnails: func() capacity.Reading {
			if svc := a.sessions.service(); svc != nil {
				return svc.ThumbnailReading()
			}
			return capacity.Unmeasured("no Session media service is attached")
		},
		BotShell:      a.botShellObservation,
		Devices:       func() capacity.Reading { return a.host.httpServer().GateCapacityReading(false) },
		SecurityAudit: func() capacity.Reading { return a.host.httpServer().GateCapacityReading(true) },
		PushSubscriptions: func() capacity.Reading {
			if a.ext == nil {
				return configOpsReading(nil)()
			}
			return configOpsReading(a.ext.configOps.PushReading)()
		},
		NotificationRules: func() capacity.Reading {
			if a.ext == nil {
				return configOpsReading(nil)()
			}
			return configOpsReading(a.ext.configOps.NotificationRulesReading)()
		},
		ScreenStreams: httpSrv.ScreenEventReading,
		RouteKeys:     httpSrv.RouteKeyReading,
	}
}

func (a *integrationsAssembly) populateDiagnostics(ctx context.Context, out *contract.Diagnostics) {
	if a.ext != nil && a.ext.orchestrator.BrokerDiagnostics != nil {
		out.Broker = a.ext.orchestrator.BrokerDiagnostics(ctx)
	}
	out.OK = out.OK && (out.Broker == nil || !out.Broker.Beat.Stalled)
	out.Platform = a.configCloud.platformDiagnostics(ctx)
	if a.ext != nil && a.ext.work.ProposalDiagnostics != nil {
		out.Proposals = a.ext.work.ProposalDiagnostics(ctx)
	}
	out.Terminals = a.sessions.terminalDiagnostics()
	a.host.httpServer().PopulateDiagnostics(ctx, out)
}

func (a *integrationsAssembly) antigravityAccountQuota() func(context.Context) (*contract.SessionLimits, error) {
	host := a.ownedHost(session.AssistantAntigravity)
	if host == nil {
		return nil
	}
	return host.AccountQuota
}

// StartRefusalMetrics starts HTTP accounting and subscribes to Bot tool refusals.
func (s *Server) StartRefusalMetrics(ctx context.Context) func() {
	return s.Server.StartRefusalMetrics(ctx, func(rt *refusalmetrics.Runtime) func() {
		if s.ext == nil || s.ext.projectAssistants == nil {
			return func() {}
		}
		return s.ext.projectAssistants.RegisterToolRefusalObserver(func(botID, tool, code, field string) {
			rt.Record(refusalmetrics.Event{
				Source: refusalmetrics.SourceBotTool, Code: code, Target: tool,
				Caller: "bot", Rule: field, Subject: botID,
			})
		})
	})
}
