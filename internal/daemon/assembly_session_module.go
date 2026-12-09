package daemon

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/modelcatalog"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type sessionAssembly struct {
	host         daemonHost
	ext          *featureBindings
	lifecycle    *sessionLifecycleAssembly
	work         *workAssembly
	orchestrator *orchestratorAssembly
	projects     *projectsAssembly
	configCloud  *configCloudAssembly
	integrations *integrationsAssembly
}

func (a *sessionAssembly) service() daemonports.SessionService {
	if a == nil || a.ext == nil {
		return nil
	}
	return a.ext.sessions
}

func (a *sessionAssembly) screens() *app.Screens {
	if svc := a.service(); svc != nil {
		return svc.Screens()
	}
	return nil
}

func (a *sessionAssembly) runtime() daemonports.SessionRuntime {
	providers := a.host.sessionProviders()
	cfg := a.host.config()
	rt := daemonports.SessionRuntime{
		Store:             a.host.storeHandle(),
		Authority:         func() *auth.Authority { return daemonports.GateForConfig(cfg).Authority() },
		CloudTerminalLine: func() httptransport.CloudTerminalLine { return daemonports.CloudTerminalLineFor(a.host.config().Dir) },
		ProjectDir: func(ctx context.Context, id string) (string, bool) {
			p, ok := a.projects.workV2Project(ctx, id)
			return p.Path, ok
		},
		WarmShellCount: func() int { return a.warmShells().Count() },
		TerminalHosts:  providers.TerminalHosts(),
		Core:           a.coreRuntime(),
		NoteView:       a.work.viewSession,
		AdmitSession:   a.lifecycle.admitPinnedSessionRequest,
		RefuseShell: func(w http.ResponseWriter, r *http.Request) bool {
			if lc := a.host.lifecycleSvc(); lc != nil {
				return lc.RefuseOrdinaryShell(w, r)
			}
			httptransport.WriteNoSuchRoute(w, r)
			return true
		},
		HandleSessionExtension: a.handleExtension,
		CallbackOutput: func(w http.ResponseWriter, r *http.Request, sessionID, shellID string) {
			if lc := a.host.lifecycleSvc(); lc != nil {
				lc.SessionCallbackOutput(w, r, sessionID, shellID)
				return
			}
			httptransport.WriteNoSuchRoute(w, r)
		},
		ShellOutputs: func() daemonports.SessionShellOutputs {
			reader, _ := a.host.sessionProviders().Inventory().Identity.(daemonports.SessionShellOutputs)
			return reader
		},
		FindForRead: a.findForRead,
		Focus:       func(ctx context.Context, id string) (session.Session, error) { return a.actions().Focus(ctx, id) },
		SubmitTyped: func(ctx context.Context, id, typed string) (session.Session, error) {
			return a.actions().SubmitTyped(ctx, id, typed)
		},
		Key: func(ctx context.Context, id, key, expect string) (session.Session, error) {
			return a.actions().Key(ctx, id, key, expect)
		},
		Boot:            a.host.bootIDFunc(),
		Reading:         a.host.reading,
		FreshReading:    a.host.freshReading,
		RestoreChildren: a.restoreChildren,
		RestoreTitle:    a.restoreTitle,
		ArchiveTitle:    a.lifecycle.displayLabel,
		InstalledRoles:  a.installedRoles,
		TryOpening:      daemonports.TryOpening,
		Import:          a.importSession,
		CloseAndArchive: a.closeAndArchive,
		Media:           a.mediaRuntime(),
		PublishScreen:   a.host.httpServer().PublishScreen,
		PromptSuggestion: func(item session.Session, requested string, now time.Time) *contract.PromptSuggestion {
			if a.ext != nil && a.ext.sessionFeatures.PromptSuggestion != nil {
				return a.ext.sessionFeatures.PromptSuggestion(item, requested, now)
			}
			return nil
		},
	}
	if icons := a.projects.icons(); icons != nil {
		rt.PlaceLabel = icons.Label
		rt.PlaceIcon = func(cwd string) *contract.Icon { return daemonports.WireIcon(icons.For(cwd)) }
	}
	return rt
}

func (a *sessionAssembly) mediaRuntime() daemonports.SessionMediaRuntime {
	providers := a.host.sessionProviders()
	rt := daemonports.SessionMediaRuntime{
		Find:              a.find,
		RecordPath:        a.recordPath,
		AdmitPinnedTarget: a.lifecycle.admitPinnedTarget,
		ExecutionMachine:  a.lifecycle.executionMachine,
		OwnedHistory: func(assistant session.Assistant) daemonports.SessionOwnedHistory {
			if h := a.integrations.ownedHost(assistant); h != nil {
				return h
			}
			return nil
		},
		DescribeSession: func(ctx context.Context, item session.Session, info *contract.SessionInfo) {
			if a.ext != nil && a.ext.sessionFeatures.Rotation != nil {
				info.Rotation = a.ext.sessionFeatures.Rotation(ctx, item)
			}
			if a.ext != nil && a.ext.orchestrator.FillWorkflowInfo != nil {
				a.ext.orchestrator.FillWorkflowInfo(ctx, item, info)
			} else {
				info.Workflow = &contract.SessionWorkflow{State: "legacy_unsnapshotted"}
			}
			if a.ext != nil && a.ext.projectsOps != nil {
				a.ext.projectsOps.FillCodegraphGuidance(ctx, item, info)
			}
		},
		DescribeProject: func(ctx context.Context, cwd string, info *contract.SessionInfo) {
			if a.ext != nil && a.ext.projectsOps != nil {
				a.ext.projectsOps.FillSessionLinks(ctx, cwd, info)
				info.DevStack = a.ext.projectsOps.SessionDevStackSetup(cwd)
				return
			}
			info.Links = []contract.ProjectLink{}
			info.Deploy = []contract.ProjectLink{}
			info.LinksObservedAt = float64(time.Now().UnixMilli()) / 1000
			info.DevStack = contract.ProjectServerSetupMissing
		},
		NamingAssistant: func(item session.Session) (string, error) {
			if a.ext != nil && a.ext.sessionFeatures.NamingAssistant != nil {
				return a.ext.sessionFeatures.NamingAssistant(item)
			}
			return "", nil
		},
		Screen:        providers.Inventory().Screen,
		SessionLimits: a.limits,
		SpecialLimits: func(assistant session.Assistant, at time.Time) *contract.SessionLimits {
			if a.ext == nil || a.ext.observability == nil {
				return nil
			}
			if assistant == session.AssistantGrok {
				return a.ext.observability.GrokSessionLimits(at)
			}
			return a.ext.observability.GeminiSessionLimits(at)
		},
		ReadModelCatalog: func(agent string) (modelcatalog.Catalog, error) {
			return a.configCloud.readModelCatalog(agent)
		},
		BotImageOutputs: func(conversation string) (projectassistant.OutputTools, bool) {
			if a.ext != nil && a.ext.projectAssistants != nil {
				return a.ext.projectAssistants.BotImageOutputs(conversation)
			}
			return nil, false
		},
		Receipted: daemonports.ReceiptedOver(a.host.storeHandle().Tasks.Receipts),
		Audit:     a.configCloud.audit,
	}
	if remote := providers.RemoteControl(); remote != nil {
		rt.RemotePage = remote.Page
		rt.RemoteControls, _ = remote.(ports.ClaudeRemoteControls)
	}
	if broker := a.host.brokerHandle(); broker != nil {
		rt.WhoAmI = broker.WhoAmI
		rt.TaskRecord = broker.Ledger.Record
		rt.LiveTasks = broker.Ledger.LiveTasks
		rt.TaskPath = broker.Ledger.Resources.Tasks.Path
	}
	if icons := a.projects.icons(); icons != nil {
		rt.ProjectScope = icons.MatchSpelled
		rt.SavedIcons = icons.SavedCount
	}
	if providers.Inventory().Held != nil {
		rt.ScreenCaptureSlots = func() capacity.Reading {
			_, slots := a.host.sessionProviders().Inventory().Held.Reading()
			return slots
		}
	}
	return rt
}

func (a *sessionAssembly) importSession(ctx context.Context, assistant, cwd, conversation string) (session.Session, error) {
	h := a.integrations.ownedHost(session.Assistant(assistant))
	if h == nil {
		return session.Session{}, app.StartRefusal{Status: http.StatusServiceUnavailable, Code: "provider_foundation_unavailable", Message: "Antigravity ACP session host is not available"}
	}
	return h.Import(ctx, cwd, conversation)
}

// CloudTerminalService shares the same terminal service and leases with the signed
// Cloud ingress without exposing a local HTTP route for it.
func (s *Server) CloudTerminalService() (*terminals.Service, error) {
	if s.ext != nil && s.ext.sessions != nil {
		return s.ext.sessions.TerminalService()
	}
	return nil, errors.New("no terminal service is configured")
}

// CloudTerminalProject resolves an authorized open against the shared project catalog.
func (s *Server) CloudTerminalProject(ctx context.Context, id string) (string, bool) {
	p, ok := s.projects.workV2Project(ctx, id)
	return p.Path, ok
}

func (a *sessionAssembly) terminalDiagnostics() *contract.TerminalDiagnostics {
	out := &contract.TerminalDiagnostics{}
	if svc := a.service(); svc != nil {
		out.Osascript = svc.OsascriptDiagnostics()
		leases, streams := svc.TerminalStats()
		out.Leases, out.Streams = int64(leases), int64(streams)
	}
	return out
}

// recordPath is where an assistant keeps its own account of one session.
//
// Empty means there is nothing to read, which is different from a file that
// could not be read: a session whose conversation id was never recovered from
// its command line has no record to point at, and saying "unreadable" there
// would blame the disk for a missing identifier.
//
// The answer is transcript.Host.RecordPath's, the one rule every reader of a
// Session's record shares: a Claude record is under the directory the
// registry says the session was launched in, and only without that under the
// directory the scan found the process in.
func (a *sessionAssembly) recordPath(item session.Session) string {
	if h, ok := a.host.sessionProviders().Inventory().Identity.(*transcript.Host); ok {
		return h.RecordPath(item)
	}
	// A daemon whose identity port is not the host has no registry, so the
	// same rule falls back to the scan's directory.
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return (&transcript.Host{Home: home}).RecordPath(item)
}
