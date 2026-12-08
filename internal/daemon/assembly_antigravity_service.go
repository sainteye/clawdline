package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/squadfiles"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func antigravityService(s *Server) daemonports.AntigravityService {
	if s.ext == nil {
		return nil
	}
	return s.ext.antigravity
}

// StartAntigravityRuntime starts the provider owners before the daemon serves.
func (s *Server) StartAntigravityRuntime(ctx context.Context) func() {
	if ag := antigravityService(s); ag != nil {
		ag.Start(ctx)
		return func() { _ = ag.Close() }
	}
	return func() {}
}

// RegisteredProjectPath checks the current Project catalog for a canonical root.
func RegisteredProjectPath(s *Server, ctx context.Context, root string) bool {
	for _, project := range workV2Projects(s, ctx) {
		if project.Path == root {
			return true
		}
	}
	return false
}

// OwnedSessionCallbacks supply shared services used by protocol-owned Sessions.
func OwnedSessionCallbacks(s *Server) (
	title func(context.Context, session.Session), quota func(*contract.SessionLimits, error), memory func(string) string,
) {
	return func(ctx context.Context, item session.Session) {
			automaticOwnedTitle(s, ctx, item)
		}, func(reading *contract.SessionLimits, err error) {
			recordNativeGeminiQuota(s, reading, err)
		}, func(dir string) string {
			return memoryLaunchText(s, dir)
		}
}

func ownedHost(s *Server, assistant session.Assistant) *antigravitysession.Host {
	if ag := antigravityService(s); ag != nil {
		return ag.OwnedHost(assistant)
	}
	return nil
}

func ownedHosts(s *Server) []*antigravitysession.Host {
	if ag := antigravityService(s); ag != nil {
		return ag.OwnedHosts()
	}
	return nil
}

func ownedAntigravityUnavailable() error {
	return &antigravitysession.Error{Code: "unavailable", Delivery: "not_written"}
}

func openOwnedAssistant(s *Server, ctx context.Context, starter app.Starter, place projects.Place, persona, model string, addDirs []string, assistant string) (session.Session, error) {
	if ag := antigravityService(s); ag != nil {
		return ag.OpenOwnedAssistant(ctx, starter, place, persona, model, addDirs, assistant)
	}
	return session.Session{}, ownedAntigravityUnavailable()
}

func openOwnedAntigravityChild(s *Server, ctx context.Context, r brokerstate.Record, cwd, launchID string, files squadfiles.Files, workflow workflowlaunch.Prepared) (brokerstate.OwnedChild, error) {
	if ag := antigravityService(s); ag != nil {
		return ag.OpenOwnedChild(ctx, r, cwd, launchID, files, workflow)
	}
	return brokerstate.OwnedChild{}, ownedAntigravityUnavailable()
}

func stopOwnedAntigravityChild(s *Server, ctx context.Context, id, native, cwd string) error {
	if ag := antigravityService(s); ag != nil {
		return ag.StopOwnedChild(ctx, id, native, cwd)
	}
	return ownedAntigravityUnavailable()
}

func pastOwnedAssistant(s *Server, w http.ResponseWriter, r *http.Request, ctx context.Context, place projects.Place, limit int, assistant string) {
	ag := antigravityService(s)
	if ag == nil || ag.OwnedHost(session.Assistant(assistant)) == nil {
		daemonports.RefuseOwnedFoundation(w, assistant)
		return
	}
	out, err := ag.OwnedHistory(ctx, place, assistant, r.URL.Query().Get("cursor"), limit)
	if err != nil {
		var refusal app.StartRefusal
		if errors.As(err, &refusal) {
			daemonports.WritePlaceRefusal(w, refusal.Status, refusal.Code, refusal.Message, refusal.App)
		} else {
			daemonports.RefuseOwnedFoundation(w, assistant)
		}
		return
	}
	httptransport.WriteJSON(w, out)
}

func resumeOwnedAssistant(s *Server, w http.ResponseWriter, r *http.Request, id, conversation, persona, assistant string) {
	ag := antigravityService(s)
	if ag == nil || ag.OwnedHost(session.Assistant(assistant)) == nil {
		daemonports.RefuseOwnedFoundation(w, assistant)
		return
	}
	release, ok := daemonports.AdmitOpening(w, r)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	place, ok := registeredPlaceForStart(s, id)
	if !ok {
		place, ok = starter(s, readForStart(s, ctx)).Place(ctx, id)
	}
	if !ok {
		daemonports.WritePlaceRefusal(w, http.StatusNotFound, "not_found", "No place named that", "")
		return
	}
	out, err := ag.ResumeOwnedAssistant(ctx, place, conversation, persona, assistant)
	if err != nil {
		var refusal app.StartRefusal
		if errors.As(err, &refusal) {
			daemonports.WritePlaceRefusal(w, refusal.Status, refusal.Code, refusal.Message, refusal.App)
		} else {
			daemonports.RefuseOwnedFoundation(w, assistant)
		}
		return
	}
	httptransport.WriteJSON(w, out)
	if ready := lists(s).startConfirmed(out.ID); ready != nil {
		go ready()
	}
}

func antigravityProjectConsentRoute(s *Server, w http.ResponseWriter, r *http.Request, place string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, 405, "method_not_allowed", "Read Antigravity consent with GET or change it with POST.")
		return
	}
	if r.URL.RawQuery != "" {
		httptransport.WriteRefusal(w, 400, "bad_request", "Antigravity consent takes no query fields.")
		return
	}
	if r.Method == http.MethodPost && (!httptransport.MaySend(r) || httptransport.ActorOf(r) == "") {
		httptransport.WriteRefusal(w, 403, "forbidden", "Changing Antigravity consent requires send access to this machine.")
		return
	}
	project, found := workV2Project(s, r.Context(), place)
	if !found {
		httptransport.WriteRefusal(w, 404, "project_not_found", "Choose a Project that this machine currently lists.")
		return
	}
	ag := antigravityService(s)
	if ag == nil {
		httptransport.WriteRefusal(w, 503, "antigravity_project_unavailable", "Antigravity consent is unavailable on this machine. Read its status again before changing it.")
		return
	}
	out, ok := ag.ProjectConsent(w, r, project.Path, func(canonical []byte) (string, string, string) {
		// Bind the receipt to the authenticated actor and route. Changed input
		// under the same key conflicts instead of creating a new operation.
		route := []byte(httptransport.RoutePath(r))
		return httptransport.RequestDigest([]byte(httptransport.ActorOf(r))), httptransport.RequestDigest(route, []byte(r.Header.Get("Idempotency-Key"))), httptransport.RequestDigest([]byte(r.Method), route, canonical)
	}, httptransport.WriteRefusal)
	if ok {
		httptransport.WriteJSON(w, out)
	}
}
