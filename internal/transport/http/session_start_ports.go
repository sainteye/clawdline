package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/terminal/owned"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/productcopy"
)

// MaxSignInCheckAgeSeconds is how long a proven signed-in CLI check is reused
// before running `claude auth status` or `codex login status` again
// (`places.sign_in_check_age_seconds`). Signed-out and unknown results are
// never cached so signing in lets the next start proceed immediately.
const MaxSignInCheckAgeSeconds = 300

var (
	// opening admits one terminal opening at a time and three more waiting.
	opening   = make(chan struct{}, 1)
	openQueue = make(chan struct{}, 4)
)

// recorder keeps what a handler wrote so it can be filed under its key.
type recorder struct {
	header      http.Header
	status      int
	body        bytes.Buffer
	refusalCode string
	refusalRule string
}

func (r *recorder) Header() http.Header { return r.header }
func (r *recorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}
func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(b)
}
func (r *recorder) ClawdlineRefusalCode(code string) {
	if r.refusalCode == "" {
		r.refusalCode = code
	}
}
func (r *recorder) ClawdlineRefusalRule(rule string) {
	if r.refusalRule == "" {
		r.refusalRule = rule
	}
}

func writePlaceRefusal(w http.ResponseWriter, status int, code, message, app string) {
	writePlaceError(w, status, contract.PlaceError{Code: code, Message: message, App: app})
}

func writePlaceError(w http.ResponseWriter, status int, refusal contract.PlaceError) {
	markRefusalCode(w, refusal.Code)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	refusal.RequestID = requestID()
	_ = enc.Encode(contract.PlaceRefusal{Error: refusal})
}

// Identity, composer evidence and permission mapping are required before the
// foundation can open a real Session. Keep every old-provider fallback closed.
func refuseOwnedFoundation(w http.ResponseWriter, assistant string) {
	if assistant == projects.AssistantGrok {
		writePlaceRefusal(w, http.StatusConflict, "provider_integration_unavailable", "The official Grok Build CLI is missing or its coding protocol has not been verified on this machine.", "Grok")
		return
	}
	const message = "Antigravity Session identity and interactive readiness have not been verified on this machine."
	writePlaceError(w, http.StatusConflict, contract.PlaceError{
		Code: "provider_integration_unavailable", Message: message, App: "Antigravity",
		DetailKey: productcopy.HTTPRefusalKey(message),
	})
}

// admitOpening takes the one opening slot, waiting in a bounded queue.
func admitOpening(w http.ResponseWriter, r *http.Request) (func(), bool) {
	select {
	case openQueue <- struct{}{}:
	default:
		writePlaceRefusal(w, http.StatusTooManyRequests, "terminal_busy",
			"Other sessions are already being opened on this machine; try again shortly.", "")
		return nil, false
	}
	select {
	case opening <- struct{}{}:
		return func() { <-opening; <-openQueue }, true
	case <-r.Context().Done():
		<-openQueue
		return nil, false
	}
}

// writeStartRefusal writes a Starter refusal and answers its code.
func writeStartRefusal(w http.ResponseWriter, err error) string {
	if errors.Is(err, ErrSquadLaunchDefinition) {
		writePlaceRefusal(w, http.StatusBadRequest, "unknown_persona", "No installed role has that ID.", "")
		return "unknown_persona"
	}
	if errors.Is(err, ErrSquadLaunchProject) {
		writePlaceRefusal(w, http.StatusBadRequest, "unknown_project", "The Project scope is unavailable.", "")
		return "unknown_project"
	}
	var refusal app.StartRefusal
	if errors.As(err, &refusal) {
		writePlaceRefusal(w, refusal.Status, refusal.Code, refusal.Message, refusal.App)
		return refusal.Code
	}
	// Not `err.Error()`. Everything typed has already been answered above;
	// what is left is this daemon's own plumbing, whose words are file paths,
	// command lines and library sentences. The machine's log is where a person
	// diagnoses that, and it is the one place with nobody else reading.
	log.Printf("start: refused: %v", err)
	writePlaceRefusal(w, http.StatusInternalServerError, "internal",
		"This machine could not open that session.", "")
	return "internal"
}

// newLauncher is the start route's launcher, whose new tmux panes get the
// same UTF-8 LANG an owned terminal's shell does.
func newLauncher() terminal.Launcher {
	l := terminal.NewLauncher()
	l.Lang = owned.Machine{}.Lang
	return l
}

func WritePlaceRefusal(w http.ResponseWriter, status int, code, detail, app string) {
	writePlaceRefusal(w, status, code, detail, app)
}
func WritePlaceError(w http.ResponseWriter, status int, refusal contract.PlaceError) {
	writePlaceError(w, status, refusal)
}
func RefuseOwnedFoundation(w http.ResponseWriter, assistant string) {
	refuseOwnedFoundation(w, assistant)
}
func NewSessionLauncher() terminal.Launcher { return newLauncher() }

type startReading = session.Inventory

func (s *Server) readForStart(ctx context.Context) startReading {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return s.freshReading(ctx)
}
func (s *Server) startReadingFrom(inv session.Inventory) startReading { return inv }
func (s *Server) starter(reading startReading) app.Starter {
	if svc := sessionService(s); svc != nil {
		return svc.PrepareStarter(reading)("")
	}
	return app.Starter{}
}
func (s *Server) warmShells() *terminal.WarmShells {
	if svc := sessionService(s); svc != nil {
		return svc.WarmShells()
	}
	return terminal.NewWarmShells()
}
func (s *Server) placeRoute(w http.ResponseWriter, r *http.Request) {
	if svc := sessionService(s); svc != nil {
		svc.ServePlace(w, r)
		return
	}
	writeNoSuchRoute(w, r)
}

// WriteSessionStartRefusal encodes a typed start failure and returns its audit code.
func WriteSessionStartRefusal(w http.ResponseWriter, err error) string {
	return writeStartRefusal(w, err)
}
