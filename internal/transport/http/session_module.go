package http

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type SessionShellOutputs interface {
	ShellOutput(context.Context, session.Session, string, int64) (transcript.ShellOutput, bool)
}

// SessionRuntime supplies only the capabilities shared with the core Session,
// broker, access and project surfaces.
type SessionRuntime struct {
	Store             *store.Store
	Authority         func() *auth.Authority
	CloudTerminalLine func() CloudTerminalLine
	ProjectDir        func(context.Context, string) (string, bool)
	WarmShellCount    func() int
	TerminalHosts     []ports.TerminalHost
	PublishScreen     func(string, string)
	NoteView          func(string, time.Time)
	PromptSuggestion  func(session.Session, string, time.Time) *contract.PromptSuggestion
	AdmitSession      func(http.ResponseWriter, *http.Request) bool
	RefuseShell       func(http.ResponseWriter, *http.Request) bool
	SessionFallback   http.HandlerFunc
	CallbackOutput    func(http.ResponseWriter, *http.Request, string, string)
	ShellOutputs      func() SessionShellOutputs
	FindForRead       func(context.Context, string) (session.Session, error)
	Focus             func(context.Context, string) (session.Session, error)
	SubmitTyped       func(context.Context, string, string) (session.Session, error)
	Key               func(context.Context, string, string, string) (session.Session, error)
	Boot              BootIDFunc
	Reading           func(context.Context) session.Inventory
	FreshReading      func(context.Context) session.Inventory
	RestoreChildren   func(context.Context, []session.Session) map[string]bool
	RestoreTitle      func(context.Context, session.Session) string
	ArchiveTitle      func(context.Context, session.Session) string
	PlaceLabel        func(string) string
	PlaceIcon         func(string) *contract.Icon
	InstalledRoles    func(context.Context) func(string) bool
	TryOpening        func(context.Context) (func(), bool)
	PrepareStarter    func(session.Inventory) func(string) app.Starter
	Import            func(context.Context, string, string, string) (session.Session, error)
	CloseAndArchive   func(http.ResponseWriter, *http.Request, string, contract.ArchiveRequest) (store.ArchiveRow, bool)
	Media             SessionMediaRuntime
}

// SessionOwnedHistory reads a native Session's messages, facts and image anchors.
type SessionOwnedHistory interface {
	TranscriptPage(context.Context, session.Session, int, int64, string, ...bool) (contract.TranscriptPage, error)
	ToolEntry(context.Context, session.Session, string) (contract.TranscriptEntry, error)
	Facts(session.Session) (antigravitysession.Facts, error)
	ImageAddress(context.Context, session.Session) (string, int64, error)
	ImageReplyOrdinal(context.Context, session.Session, string, int64) (int64, error)
}

// SessionMediaRuntime supplies the core authorities used by Session media and Playbooks.
type SessionMediaRuntime struct {
	Find               func(context.Context, string) (session.Session, error)
	RecordPath         func(session.Session) string
	AdmitPinnedTarget  func(http.ResponseWriter, *http.Request, string) bool
	ExecutionMachine   func() string
	OwnedHistory       func(session.Assistant) SessionOwnedHistory
	RemotePage         func(context.Context, session.Session, int, int64, int64, string) (contract.TranscriptPage, error)
	RemoteControls     ports.ClaudeRemoteControls
	WireMenu           func(session.Session) any
	DescribeSession    func(context.Context, session.Session, *contract.SessionInfo)
	DescribeProject    func(context.Context, string, *contract.SessionInfo)
	NamingAssistant    func(session.Session) (string, error)
	Screen             ports.ScreenHost
	SessionLimits      func(session.Assistant, time.Time) *contract.SessionLimits
	SpecialLimits      func(session.Assistant, time.Time) *contract.SessionLimits
	ReadModelCatalog   func(string) (mc.Catalog, error)
	WhoAmI             func(context.Context, string) (orchestrator.Identity, error)
	TaskRecord         func(context.Context, string) (orchestrator.Record, string, error)
	LiveTasks          func(context.Context) ([]orchestrator.Record, error)
	TaskPath           func(string) string
	BotImageOutputs    func(string) (projectassistant.OutputTools, bool)
	Receipted          func(http.ResponseWriter, *http.Request, store.ReceiptKey, string, func(int) bool, func(http.ResponseWriter))
	Audit              func(string, map[string]string)
	ProjectScope       func(string, func(string) string) (string, string, bool)
	SavedIcons         func() int64
	ScreenCaptureSlots func() capacity.Reading
}

// SessionService connects the module to the core Session actions, diagnostics,
// event stream and signed Cloud terminal ingress.
type SessionService interface {
	Key(context.Context, http.ResponseWriter, string, []byte)
	Archive(http.ResponseWriter, *http.Request, string, []byte)
	Records() (*app.SessionRestore, *app.SessionArchive)
	RestoreRowsReading() capacity.Reading
	ArchiveRowsReading() capacity.Reading
	Screens() *app.Screens
	TerminalService() (*terminals.Service, error)
	TerminalStats() (leases, streams int)
	AgentTranscriptPage(string, session.Session, string, int, int64) contract.TranscriptPage
	ActionPictures() app.Pictures
	OnPicturesStored(func())
	ArtifactThumbnail(string, []byte) (artifacts.Thumbnail, error)
	ThumbnailReading() capacity.Reading
	TranscriptBaselinesReading(bool) capacity.Reading
	SnippetsReading(bool) capacity.Reading
}

// WithSessionService attaches a bound Sessions module to the shared runtime.
func WithSessionService(svc SessionService) Option {
	return func(s *Server) {
		if svc == nil {
			return
		}
		s.ensureExt().sessions = svc
		if restore, _ := svc.Records(); restore != nil && s.readings != nil {
			s.readings.Observe(restore.Observe)
		}
		s.reloadPromptSuggestions()
	}
}

func sessionService(s *Server) SessionService {
	if s.ext == nil {
		return nil
	}
	return s.ext.sessions
}

func sessionScreens(s *Server) *app.Screens {
	if svc := sessionService(s); svc != nil {
		return svc.Screens()
	}
	return nil
}

func (s *Server) transcriptBaselinesReading(rows bool) capacity.Reading {
	if svc := sessionService(s); svc != nil {
		return svc.TranscriptBaselinesReading(rows)
	}
	return capacity.Unmeasured("no Session media service is attached")
}

func (s *Server) snippetsReading(fullest bool) capacity.Reading {
	if svc := sessionService(s); svc != nil {
		return svc.SnippetsReading(fullest)
	}
	return capacity.Unmeasured("no Session media service is attached")
}

// SessionRuntimeFor returns the capabilities to bind after transport construction.
func SessionRuntimeFor(s *Server) SessionRuntime {
	rt := SessionRuntime{
		Store:             s.store,
		Authority:         func() *auth.Authority { return s.gate().auth },
		CloudTerminalLine: s.cloudTerminalLine,
		ProjectDir:        s.CloudTerminalProject,
		WarmShellCount:    func() int { return s.warmShells().Count() },
		TerminalHosts:     s.terminals,
		NoteView:          s.viewWorkSession,
		AdmitSession:      s.admitPinnedSessionRequest,
		RefuseShell:       s.refuseOrdinaryShell,
		SessionFallback:   s.coreSessionSubroute,
		CallbackOutput:    s.sessionCallbackOutput,
		ShellOutputs: func() SessionShellOutputs {
			reader, _ := s.inventory.Identity.(SessionShellOutputs)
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
		TryOpening:      tryOpening,
		PrepareStarter: func(inv session.Inventory) func(string) app.Starter {
			reading := s.startReadingFrom(inv)
			return func(cwd string) app.Starter {
				rowReading := reading
				rowReading.live = append(append([]string(nil), reading.live...), cwd)
				return s.starter(rowReading)
			}
		},
		Import:          s.importSession,
		CloseAndArchive: s.closeAndArchive,
		Media:           s.sessionMediaRuntime(),
	}
	if s.screenBus != nil {
		rt.PublishScreen = s.screenBus.publish
	}
	rt.PromptSuggestion = s.promptSuggestion
	if icons := s.ProjectIcons(); icons != nil {
		rt.PlaceLabel = icons.Label
		rt.PlaceIcon = func(cwd string) *contract.Icon { return wireIcon(icons.For(cwd)) }
	}
	return rt
}

func (s *Server) sessionMediaRuntime() SessionMediaRuntime {
	rt := SessionMediaRuntime{
		Find:              s.FindSession,
		RecordPath:        s.recordPath,
		AdmitPinnedTarget: s.admitPinnedTarget,
		ExecutionMachine:  s.executionMachine,
		OwnedHistory: func(assistant session.Assistant) SessionOwnedHistory {
			if h := s.ownedHost(assistant); h != nil {
				return h
			}
			return nil
		},
		WireMenu: func(item session.Session) any { return wireMenu(item) },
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
		Screen:        s.inventory.Screen,
		SessionLimits: s.sessionLimits,
		SpecialLimits: func(assistant session.Assistant, at time.Time) *contract.SessionLimits {
			if assistant == session.AssistantGrok {
				return s.grokSessionLimits(at)
			}
			return s.geminiSessionLimits(at)
		},
		ReadModelCatalog: s.readModelCatalog,
		BotImageOutputs:  s.botImageOutputs,
		Receipted:        s.receipted,
		Audit:            s.audit,
	}
	if s.claudeRemote != nil {
		rt.RemotePage = s.claudeRemote.Page
		rt.RemoteControls, _ = s.claudeRemote.(ports.ClaudeRemoteControls)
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
	if s.inventory.Held != nil {
		rt.ScreenCaptureSlots = func() capacity.Reading {
			_, slots := s.inventory.Held.Reading()
			return slots
		}
	}
	return rt
}

func (s *Server) importSession(ctx context.Context, assistant, cwd, conversation string) (session.Session, error) {
	h := s.ownedHost(session.Assistant(assistant))
	if h == nil {
		return session.Session{}, app.StartRefusal{Status: http.StatusServiceUnavailable, Code: "provider_foundation_unavailable", Message: "Antigravity ACP session host is not available"}
	}
	return h.Import(ctx, cwd, conversation)
}

// CloudTerminalService shares the same terminal service and leases with the signed
// Cloud ingress without exposing a local HTTP route for it.
func (s *Server) CloudTerminalService() (*terminals.Service, error) {
	if svc := sessionService(s); svc != nil {
		return svc.TerminalService()
	}
	return nil, errors.New("no terminal service is configured")
}

// CloudTerminalProject resolves an authorized open against the shared project catalog.
func (s *Server) CloudTerminalProject(ctx context.Context, id string) (string, bool) {
	p, ok := s.workV2Project(ctx, id)
	return p.Path, ok
}

func terminalDiagnostics(s *Server) *contract.TerminalDiagnostics {
	out := &contract.TerminalDiagnostics{Osascript: osascriptDiagnostics()}
	if svc := sessionService(s); svc != nil {
		leases, streams := svc.TerminalStats()
		out.Leases, out.Streams = int64(leases), int64(streams)
	}
	return out
}

func (s *Server) sessionKeyWrite(ctx context.Context, w http.ResponseWriter, r *http.Request, id string) {
	svc := sessionService(s)
	if svc == nil {
		writeNoSuchRoute(w, r)
		return
	}
	s.sessionWrite(w, r, keyBodyLimit, func(string, int64) string {
		return "That is larger than one key. A key is \"1\"…\"9\", \"tab\", \"shift+tab\", \"submit\" or \"enter\"."
	}, func(w http.ResponseWriter, raw []byte) {
		svc.Key(ctx, w, id, raw)
	})
}

func (s *Server) sessionArchiveWrite(w http.ResponseWriter, r *http.Request, id string) {
	svc := sessionService(s)
	if svc == nil {
		writeNoSuchRoute(w, r)
		return
	}
	// A close and a record; a retried POST must not close a second time
	// or answer differently, so unlike a close it has to name its key.
	if strings.TrimSpace(r.Header.Get("Idempotency-Key")) == "" {
		writeRefusal(w, http.StatusBadRequest, "bad_request", "an archive needs an Idempotency-Key header")
		return
	}
	s.sessionWrite(w, r, closeBodyLimit, func(size string, limit int64) string {
		return fmt.Sprintf("That was %s bytes and an archive's options are at most %d.", size, limit)
	}, func(w http.ResponseWriter, raw []byte) {
		svc.Archive(w, r, id, raw)
	})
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
func (s *Server) recordPath(item session.Session) string {
	if h, ok := s.inventory.Identity.(*transcript.Host); ok {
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
