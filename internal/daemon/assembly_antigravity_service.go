package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type integrationsAssembly struct {
	host         daemonHost
	ext          *featureBindings
	sessions     *sessionAssembly
	lifecycle    *sessionLifecycleAssembly
	work         *workAssembly
	orchestrator *orchestratorAssembly
	projects     *projectsAssembly
	configCloud  *configCloudAssembly
}

// StartAntigravityRuntime starts the provider owners before the daemon serves.
func (s *Server) StartAntigravityRuntime(ctx context.Context) func() {
	if s.ext != nil && s.ext.antigravity != nil {
		s.ext.antigravity.Start(ctx)
		return func() { _ = s.ext.antigravity.Close() }
	}
	return func() {}
}

// registeredProjectPath checks the current Project catalog for a canonical root.
func (a *integrationsAssembly) registeredProjectPath(ctx context.Context, root string) bool {
	for _, project := range a.projects.workV2Projects(ctx) {
		if project.Path == root {
			return true
		}
	}
	return false
}

// ownedSessionCallbacks supply shared services used by protocol-owned Sessions.
func (a *integrationsAssembly) ownedSessionCallbacks() (
	title func(context.Context, session.Session), quota func(*contract.SessionLimits, error), memory func(string) string,
) {
	return func(ctx context.Context, item session.Session) {
			if a.ext != nil && a.ext.sessionFeatures.AutomaticTitle != nil {
				a.ext.sessionFeatures.AutomaticTitle(ctx, item)
			}
		}, func(reading *contract.SessionLimits, err error) {
			if a.ext != nil && a.ext.observability != nil {
				a.ext.observability.RecordNativeGeminiQuota(reading, err)
			}
		}, a.projects.memoryLaunchText
}

func (a *integrationsAssembly) ownedHost(assistant session.Assistant) *antigravitysession.Host {
	if a.ext != nil && a.ext.antigravity != nil {
		return a.ext.antigravity.OwnedHost(assistant)
	}
	return nil
}

func (a *integrationsAssembly) ownedHosts() []*antigravitysession.Host {
	if a.ext != nil && a.ext.antigravity != nil {
		return a.ext.antigravity.OwnedHosts()
	}
	return nil
}

func (a *integrationsAssembly) ownedAgent(assistant session.Assistant) bool {
	return a.ownedHost(assistant) != nil
}

func ownedAntigravityUnavailable() error {
	return &antigravitysession.Error{Code: "unavailable", Delivery: "not_written"}
}

func (a *integrationsAssembly) openOwnedAssistant(ctx context.Context, starter app.Starter, place projects.Place, persona, model string, addDirs []string, assistant string) (session.Session, error) {
	if a.ext != nil && a.ext.antigravity != nil {
		return a.ext.antigravity.OpenOwnedAssistant(ctx, starter, place, persona, model, addDirs, assistant)
	}
	return session.Session{}, ownedAntigravityUnavailable()
}

func (a *integrationsAssembly) pastOwnedAssistant(w http.ResponseWriter, r *http.Request, ctx context.Context, place projects.Place, limit int, assistant string) {
	var ag daemonports.AntigravityService
	if a.ext != nil {
		ag = a.ext.antigravity
	}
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

func (a *integrationsAssembly) resumeOwnedAssistant(w http.ResponseWriter, r *http.Request, id, conversation, persona, assistant string) {
	var ag daemonports.AntigravityService
	if a.ext != nil {
		ag = a.ext.antigravity
	}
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
	place, ok := a.projects.registeredPlaceForStart(id)
	if !ok {
		place, ok = a.sessions.starter(a.sessions.readForStart(ctx)).Place(ctx, id)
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
	if ready := a.sessions.lists().startConfirmed(out.ID); ready != nil {
		go ready()
	}
}

func (a *integrationsAssembly) projectConsentRoute(w http.ResponseWriter, r *http.Request, place string) {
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
	project, found := a.projects.workV2Project(r.Context(), place)
	if !found {
		httptransport.WriteRefusal(w, 404, "project_not_found", "Choose a Project that this machine currently lists.")
		return
	}
	var ag daemonports.AntigravityService
	if a.ext != nil {
		ag = a.ext.antigravity
	}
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
