package daemon

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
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
	http2 "github.com/sainteye/clawdline/internal/transport/http"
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

func transcriptBaselinesReading(s *Server, rows bool) capacity.Reading {
	if svc := s.sessionService(); svc != nil {
		return svc.TranscriptBaselinesReading(rows)
	}
	return capacity.Unmeasured("no Session media service is attached")
}

// SessionRuntimeFor returns the capabilities to bind after transport construction.
func SessionRuntimeFor(s *Server) daemonports.SessionRuntime {
	rt := daemonports.SessionRuntime{
		Store:     s.store,
		Authority: func() *auth.Authority { return daemonports.GateForConfig(s.cfg).Authority() },
		CloudTerminalLine: func() http2.CloudTerminalLine {
			return cloudTerminalLine(s)
		},
		ProjectDir:     s.CloudTerminalProject,
		WarmShellCount: func() int { return warmShells(s).Count() },
		TerminalHosts:  s.TerminalHosts(),
		Core:           sessionCoreRuntimeFor(s),
		NoteView: func(id string, at time.Time) {
			viewWorkSession(s, id, at)
		},
		AdmitSession: func(w http.ResponseWriter, r *http.Request) bool {
			return admitPinnedSessionRequest(s, w, r)
		},
		RefuseShell: func(w http.ResponseWriter, r *http.Request) bool {
			return refuseOrdinaryShell(s, w, r)
		},
		HandleSessionExtension: func(w http.ResponseWriter, r *http.Request) bool {
			return handleSessionExtension(s, w, r)
		},
		CallbackOutput: func(w http.ResponseWriter, r *http.Request, sessionID string, shellID string) {
			sessionCallbackOutput(s, w, r, sessionID, shellID)
		},
		ShellOutputs: func() daemonports.SessionShellOutputs {
			reader, _ := s.Inventory().Identity.(daemonports.SessionShellOutputs)
			return reader
		},
		FindForRead: func(ctx context.Context, id string) (session.Session, error) {
			return FindSessionForRead(s, ctx, id)
		},
		Focus: func(ctx context.Context, id string) (session.Session, error) { return actions(s).Focus(ctx, id) },
		SubmitTyped: func(ctx context.Context, id, typed string) (session.Session, error) {
			return actions(s).SubmitTyped(ctx, id, typed)
		},
		Key: func(ctx context.Context, id, key, expect string) (session.Session, error) {
			return actions(s).Key(ctx, id, key, expect)
		},
		Boot:         s.bootID,
		Reading:      s.reading,
		FreshReading: s.freshReading,
		RestoreChildren: func(ctx context.Context, rows []session.Session) map[string]bool {
			return restoreChildren(s, ctx, rows)
		},
		RestoreTitle: func(ctx context.Context, row session.Session) string {
			return restoreTitle(s, ctx, row)
		},
		ArchiveTitle: func(ctx context.Context, item session.Session) string {
			return sessionDisplayLabel(s, ctx, item)
		},
		InstalledRoles: func(ctx context.Context) func(string) bool {
			return installedRoles(s, ctx)
		},
		TryOpening: daemonports.TryOpening,
		Import: func(ctx context.Context, assistant string, cwd string, conversation string) (session.Session, error) {
			return importSession(s, ctx, assistant, cwd, conversation)
		},
		CloseAndArchive: func(w http.ResponseWriter, r *http.Request, id string, body contract.ArchiveRequest) (store.ArchiveRow, bool) {
			return closeAndArchive(s, w, r, id, body)
		},
		Media: sessionMediaRuntime(s),
	}
	rt.PublishScreen = s.PublishScreen
	rt.PromptSuggestion = func(item session.Session, requested string, now time.Time) *contract.PromptSuggestion {
		return promptSuggestion(s, item, requested, now)
	}
	if icons := ProjectIcons(s); icons != nil {
		rt.PlaceLabel = icons.Label
		rt.PlaceIcon = func(cwd string) *contract.Icon { return daemonports.WireIcon(icons.For(cwd)) }
	}
	return rt
}

func sessionMediaRuntime(s *Server) daemonports.SessionMediaRuntime {
	rt := daemonports.SessionMediaRuntime{
		Find: func(ctx context.Context, id string) (session.Session, error) {
			return FindSession(s, ctx, id)
		},
		RecordPath: func(item session.Session) string {
			return recordPath(s, item)
		},
		AdmitPinnedTarget: func(w http.ResponseWriter, r *http.Request, id string) bool {
			return admitPinnedTarget(s, w, r, id)
		},
		ExecutionMachine: func() string {
			return executionMachine(s)
		},
		OwnedHistory: func(assistant session.Assistant) daemonports.SessionOwnedHistory {
			if h := ownedHost(s, assistant); h != nil {
				return h
			}
			return nil
		},

		DescribeSession: func(ctx context.Context, item session.Session, info *contract.SessionInfo) {
			if rotation := sessionFeaturesHooks(s).Rotation; rotation != nil {
				info.Rotation = rotation(ctx, item)
			}
			fillWorkflowInfo(s, ctx, item, info)
			fillCodegraphGuidance(s, ctx, item, info)
		},
		DescribeProject: func(ctx context.Context, cwd string, info *contract.SessionInfo) {
			fillSessionLinks(s, ctx, cwd, info)
			info.DevStack = sessionDevStackSetup(s, cwd)
		},
		NamingAssistant: func(item session.Session) (string, error) {
			if assistant := sessionFeaturesHooks(s).NamingAssistant; assistant != nil {
				return assistant(item)
			}
			return "", nil
		},
		Screen: s.Inventory().Screen,
		SessionLimits: func(assistant session.Assistant, now time.Time) *contract.SessionLimits {
			return sessionLimits(s, assistant, now)
		},
		SpecialLimits: func(assistant session.Assistant, at time.Time) *contract.SessionLimits {
			if assistant == session.AssistantGrok {
				return grokSessionLimits(s, at)
			}
			return geminiSessionLimits(s, at)
		},
		ReadModelCatalog: func(agent string) (modelcatalog.Catalog, error) {
			return readModelCatalog(s, agent)
		},
		BotImageOutputs: func(conversation string) (projectassistant.OutputTools, bool) {
			return botImageOutputs(s, conversation)
		},
		Receipted: daemonports.ReceiptedOver(s.store.Tasks.Receipts),
		Audit: func(event string, fields map[string]string) {
			audit(s, event, fields)
		},
	}
	if remote := s.RemoteControl(); remote != nil {
		rt.RemotePage = remote.Page
		rt.RemoteControls, _ = remote.(ports.ClaudeRemoteControls)
	}
	if s.broker != nil {
		rt.WhoAmI = s.broker.WhoAmI
		rt.TaskRecord = s.broker.Record
		rt.LiveTasks = s.broker.LiveRecords
		rt.TaskPath = s.broker.Resources.Tasks.Path
	}
	if icons := ProjectIcons(s); icons != nil {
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

func importSession(s *Server, ctx context.Context, assistant, cwd, conversation string) (session.Session, error) {
	h := ownedHost(s, session.Assistant(assistant))
	if h == nil {
		return session.Session{}, app.StartRefusal{Status: http.StatusServiceUnavailable, Code: "provider_foundation_unavailable", Message: "Antigravity ACP session host is not available"}
	}
	return h.Import(ctx, cwd, conversation)
}

// CloudTerminalService shares the same terminal service and leases with the signed
// Cloud ingress without exposing a local HTTP route for it.
func (s *Server) CloudTerminalService() (*terminals.Service, error) {
	if svc := s.sessionService(); svc != nil {
		return svc.TerminalService()
	}
	return nil, errors.New("no terminal service is configured")
}

// CloudTerminalProject resolves an authorized open against the shared project catalog.
func (s *Server) CloudTerminalProject(ctx context.Context, id string) (string, bool) {
	p, ok := workV2Project(s, ctx, id)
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
func recordPath(s *Server, item session.Session) string {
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
