package http

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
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
	}
	if s.screenBus != nil {
		rt.PublishScreen = s.screenBus.publish
	}
	if s.promptSuggestions != nil {
		rt.PromptSuggestion = s.promptSuggestions.observe
	}
	if icons := s.ProjectIcons(); icons != nil {
		rt.PlaceLabel = icons.Label
		rt.PlaceIcon = func(cwd string) *contract.Icon { return wireIcon(icons.For(cwd)) }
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
