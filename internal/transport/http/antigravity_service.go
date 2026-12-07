package http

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
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func (s *Server) antigravityService() AntigravityService {
	if s.ext == nil {
		return nil
	}
	return s.ext.antigravity
}

// StartAntigravityRuntime starts the provider owners before the daemon serves.
func (s *Server) StartAntigravityRuntime(ctx context.Context) func() {
	if ag := s.antigravityService(); ag != nil {
		ag.Start(ctx)
		return func() { _ = ag.Close() }
	}
	return func() {}
}

// RegisteredProjectPath checks the current Project catalog for a canonical root.
func (s *Server) RegisteredProjectPath(ctx context.Context, root string) bool {
	for _, project := range s.workV2Projects(ctx) {
		if project.Path == root {
			return true
		}
	}
	return false
}

// OwnedSessionCallbacks supply shared services used by protocol-owned Sessions.
func (s *Server) OwnedSessionCallbacks() (
	title func(context.Context, session.Session), quota func(*contract.SessionLimits, error), memory func(string) string,
) {
	return s.automaticOwnedTitle, s.recordNativeGeminiQuota, s.memoryLaunchText
}

func (s *Server) ownedHost(assistant session.Assistant) *antigravitysession.Host {
	if ag := s.antigravityService(); ag != nil {
		return ag.OwnedHost(assistant)
	}
	return nil
}

func (s *Server) ownedHosts() []*antigravitysession.Host {
	if ag := s.antigravityService(); ag != nil {
		return ag.OwnedHosts()
	}
	return nil
}

func ownedAntigravityUnavailable() error {
	return &antigravitysession.Error{Code: "unavailable", Delivery: "not_written"}
}

func (s *Server) openOwnedAssistant(ctx context.Context, starter app.Starter, place projects.Place, persona, model string, addDirs []string, assistant string) (session.Session, error) {
	if ag := s.antigravityService(); ag != nil {
		return ag.OpenOwnedAssistant(ctx, starter, place, persona, model, addDirs, assistant)
	}
	return session.Session{}, ownedAntigravityUnavailable()
}

func (s *Server) openOwnedAntigravityChild(ctx context.Context, r orchestrator.Record, cwd, launchID string, files squadfiles.Files, workflow workflowlaunch.Prepared) (orchestrator.OwnedChild, error) {
	if ag := s.antigravityService(); ag != nil {
		return ag.OpenOwnedChild(ctx, r, cwd, launchID, files, workflow)
	}
	return orchestrator.OwnedChild{}, ownedAntigravityUnavailable()
}

func (s *Server) stopOwnedAntigravityChild(ctx context.Context, id, native, cwd string) error {
	if ag := s.antigravityService(); ag != nil {
		return ag.StopOwnedChild(ctx, id, native, cwd)
	}
	return ownedAntigravityUnavailable()
}

func (s *Server) pastOwnedAssistant(w http.ResponseWriter, r *http.Request, ctx context.Context, place projects.Place, limit int, assistant string) {
	ag := s.antigravityService()
	if ag == nil || ag.OwnedHost(session.Assistant(assistant)) == nil {
		refuseOwnedFoundation(w, assistant)
		return
	}
	out, err := ag.OwnedHistory(ctx, place, assistant, r.URL.Query().Get("cursor"), limit)
	if err != nil {
		var refusal app.StartRefusal
		if errors.As(err, &refusal) {
			writePlaceRefusal(w, refusal.Status, refusal.Code, refusal.Message, refusal.App)
		} else {
			refuseOwnedFoundation(w, assistant)
		}
		return
	}
	writeJSON(w, out)
}

func (s *Server) resumeOwnedAssistant(w http.ResponseWriter, r *http.Request, id, conversation, persona, assistant string) {
	ag := s.antigravityService()
	if ag == nil || ag.OwnedHost(session.Assistant(assistant)) == nil {
		refuseOwnedFoundation(w, assistant)
		return
	}
	release, ok := admitOpening(w, r)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	place, ok := s.projectReaders().places.RegisteredForStart(id)
	if !ok {
		place, ok = s.starter(s.readForStart(ctx)).Place(ctx, id)
	}
	if !ok {
		writePlaceRefusal(w, http.StatusNotFound, "not_found", "No place named that", "")
		return
	}
	out, err := ag.ResumeOwnedAssistant(ctx, place, conversation, persona, assistant)
	if err != nil {
		var refusal app.StartRefusal
		if errors.As(err, &refusal) {
			writePlaceRefusal(w, refusal.Status, refusal.Code, refusal.Message, refusal.App)
		} else {
			refuseOwnedFoundation(w, assistant)
		}
		return
	}
	writeJSON(w, out)
	if ready := s.lists().startConfirmed(out.ID); ready != nil {
		go ready()
	}
}

func (s *Server) antigravityProjectConsentRoute(w http.ResponseWriter, r *http.Request, place string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeRefusal(w, 405, "method_not_allowed", "Read Antigravity consent with GET or change it with POST.")
		return
	}
	if r.URL.RawQuery != "" {
		writeRefusal(w, 400, "bad_request", "Antigravity consent takes no query fields.")
		return
	}
	if r.Method == http.MethodPost && (!maySend(r) || actorOf(r) == "") {
		writeRefusal(w, 403, "forbidden", "Changing Antigravity consent requires send access to this machine.")
		return
	}
	project, found := s.workV2Project(r.Context(), place)
	if !found {
		writeRefusal(w, 404, "project_not_found", "Choose a Project that this machine currently lists.")
		return
	}
	ag := s.antigravityService()
	if ag == nil {
		writeRefusal(w, 503, "antigravity_project_unavailable", "Antigravity consent is unavailable on this machine. Read its status again before changing it.")
		return
	}
	out, ok := ag.ProjectConsent(w, r, project.Path, func(canonical []byte) (string, string, string) {
		// Bind the receipt to the authenticated actor and route. Changed input
		// under the same key conflicts instead of creating a new operation.
		route := []byte(routePath(r))
		return requestDigest([]byte(actorOf(r))), requestDigest(route, []byte(r.Header.Get("Idempotency-Key"))), requestDigest([]byte(r.Method), route, canonical)
	}, writeRefusal)
	if ok {
		writeJSON(w, out)
	}
}
