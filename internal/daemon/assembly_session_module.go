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
	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (s *Server) sessionService() daemonports.SessionService {
	if s.ext == nil {
		return nil
	}
	return s.ext.sessions
}

func (s *Server) sessionScreens() *app.Screens {
	if svc := s.sessionService(); svc != nil {
		return svc.Screens()
	}
	return nil
}

func (part *sessionAssembly) transcriptBaselinesReading(rows bool) capacity.Reading {
	s := part.server
	if svc := s.sessionService(); svc != nil {
		return svc.TranscriptBaselinesReading(rows)
	}
	return capacity.Unmeasured("no Session media service is attached")
}

func (part *sessionAssembly) snippetsReading(fullest bool) capacity.Reading {
	s := part.server
	if svc := s.sessionService(); svc != nil {
		return svc.SnippetsReading(fullest)
	}
	return capacity.Unmeasured("no Session media service is attached")
}

// SessionRuntimeFor returns the capabilities to bind after transport construction.
func SessionRuntimeFor(s *Server) daemonports.SessionRuntime {
	rt := daemonports.SessionRuntime{
		Store:                  s.store,
		Authority:              func() *auth.Authority { return httptransport.GateForConfig(s.cfg).Authority() },
		CloudTerminalLine:      s.cloudTerminalLine,
		ProjectDir:             s.CloudTerminalProject,
		WarmShellCount:         func() int { return s.warmShells().Count() },
		TerminalHosts:          s.TerminalHosts(),
		Core:                   sessionCoreRuntimeFor(s),
		NoteView:               s.viewWorkSession,
		AdmitSession:           s.admitPinnedSessionRequest,
		RefuseShell:            s.refuseOrdinaryShell,
		HandleSessionExtension: s.handleSessionExtension,
		CallbackOutput:         s.sessionCallbackOutput,
		ShellOutputs: func() daemonports.SessionShellOutputs {
			reader, _ := s.Inventory().Identity.(daemonports.SessionShellOutputs)
			return reader
		},
		FindForRead: s.FindSessionForRead,
		Focus:       func(ctx context.Context, id string) (session.Session, error) { return s.actions().Focus(ctx, id) },
		SubmitTyped: func(ctx context.Context, id, typed string) (session.Session, error) {
			return s.actions().SubmitTyped(ctx, id, typed)
		},
		Key: func(ctx context.Context, id, key, expect string) (session.Session, error) {
			return s.actions().Key(ctx, id, key, expect)
		},
		Boot:            s.bootID,
		Reading:         s.reading,
		FreshReading:    s.freshReading,
		RestoreChildren: s.restoreChildren,
		RestoreTitle:    s.restoreTitle,
		ArchiveTitle:    s.sessionDisplayLabel,
		InstalledRoles:  s.installedRoles,
		TryOpening:      daemonports.TryOpening,
		Import:          s.importSession,
		CloseAndArchive: s.closeAndArchive,
		Media:           s.sessionMediaRuntime(),
	}
	rt.PublishScreen = s.PublishScreen
	rt.PromptSuggestion = s.promptSuggestion
	if icons := s.ProjectIcons(); icons != nil {
		rt.PlaceLabel = icons.Label
		rt.PlaceIcon = func(cwd string) *contract.Icon { return daemonports.WireIcon(icons.For(cwd)) }
	}
	return rt
}

func (part *sessionAssembly) sessionMediaRuntime() daemonports.SessionMediaRuntime {
	s := part.server
	rt := daemonports.SessionMediaRuntime{
		Find:              s.FindSession,
		RecordPath:        s.recordPath,
		AdmitPinnedTarget: s.admitPinnedTarget,
		ExecutionMachine:  s.executionMachine,
		OwnedHistory: func(assistant session.Assistant) daemonports.SessionOwnedHistory {
			if h := s.ownedHost(assistant); h != nil {
				return h
			}
			return nil
		},

		DescribeSession: func(ctx context.Context, item session.Session, info *contract.SessionInfo) {
			if rotation := s.sessionFeaturesHooks().Rotation; rotation != nil {
				info.Rotation = rotation(ctx, item)
			}
			s.fillWorkflowInfo(ctx, item, info)
			s.fillCodegraphGuidance(ctx, item, info)
		},
		DescribeProject: func(ctx context.Context, cwd string, info *contract.SessionInfo) {
			s.fillSessionLinks(ctx, cwd, info)
			info.DevStack = s.sessionDevStackSetup(cwd)
		},
		NamingAssistant: func(item session.Session) (string, error) {
			if assistant := s.sessionFeaturesHooks().NamingAssistant; assistant != nil {
				return assistant(item)
			}
			return "", nil
		},
		Screen:        s.Inventory().Screen,
		SessionLimits: s.sessionLimits,
		SpecialLimits: func(assistant session.Assistant, at time.Time) *contract.SessionLimits {
			if assistant == session.AssistantGrok {
				return s.grokSessionLimits(at)
			}
			return s.geminiSessionLimits(at)
		},
		ReadModelCatalog: s.readModelCatalog,
		BotImageOutputs:  s.botImageOutputs,
		Receipted:        httptransport.ReceiptedOver(s.store),
		Audit:            s.audit,
	}
	if remote := s.RemoteControl(); remote != nil {
		rt.RemotePage = remote.Page
		rt.RemoteControls, _ = remote.(ports.ClaudeRemoteControls)
	}
	if s.broker != nil {
		rt.WhoAmI = s.broker.WhoAmI
		rt.TaskRecord = s.broker.Record
		rt.LiveTasks = s.broker.LiveRecords
		rt.TaskPath = s.broker.Tasks.Path
	}
	if icons := s.ProjectIcons(); icons != nil {
		rt.ProjectScope = icons.MatchSpelled
		rt.SavedIcons = icons.SavedCount
	}
	if s.Inventory().Held != nil {
		rt.ScreenCaptureSlots = func() capacity.Reading {
			_, slots := s.Inventory().Held.Reading()
			return slots
		}
	}
	return rt
}

func (part *sessionAssembly) importSession(ctx context.Context, assistant, cwd, conversation string) (session.Session, error) {
	s := part.server
	h := s.ownedHost(session.Assistant(assistant))
	if h == nil {
		return session.Session{}, app.StartRefusal{Status: http.StatusServiceUnavailable, Code: "provider_foundation_unavailable", Message: "Antigravity ACP session host is not available"}
	}
	return h.Import(ctx, cwd, conversation)
}

// CloudTerminalService shares the same terminal service and leases with the signed
// Cloud ingress without exposing a local HTTP route for it.
func (part *sessionAssembly) CloudTerminalService() (*terminals.Service, error) {
	s := part.server
	if svc := s.sessionService(); svc != nil {
		return svc.TerminalService()
	}
	return nil, errors.New("no terminal service is configured")
}

// CloudTerminalProject resolves an authorized open against the shared project catalog.
func (part *sessionAssembly) CloudTerminalProject(ctx context.Context, id string) (string, bool) {
	s := part.server
	p, ok := s.workV2Project(ctx, id)
	return p.Path, ok
}

func terminalDiagnostics(s *Server) *contract.TerminalDiagnostics {
	out := &contract.TerminalDiagnostics{}
	if svc := s.sessionService(); svc != nil {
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
func (part *sessionAssembly) recordPath(item session.Session) string {
	s := part.server
	if h, ok := s.Inventory().Identity.(*transcript.Host); ok {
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
