package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// StartVoiceWork provides the daemon lifetime to the registered voice worker.
func (s *Server) StartVoiceWork(ctx context.Context) {
	if s.ext != nil && s.ext.startVoiceWork != nil {
		s.ext.startVoiceWork(ctx)
	}
}

// CloseComputer stops the computer driver if a ComputerService was wired.
func (s *Server) CloseComputer() error {
	if s.ext != nil && s.ext.computer != nil {
		return s.ext.computer.Close()
	}
	return nil
}

var errSquadUnavailable = errors.New("squad runtime is not attached")

func (a *integrationsAssembly) squadCatalog(ctx context.Context) (squad.Catalog, error) {
	if a.ext != nil && a.ext.squad != nil {
		return a.ext.squad.Catalog(ctx)
	}
	return squad.Catalog{}, errSquadUnavailable
}

func (a *integrationsAssembly) squadListedPlaces(ctx context.Context) []projects.Place {
	return a.projects.listProjectPlaces(a.projects.liveDirectories(ctx), int(httptransport.CapacityLimit(capacity.SquadPlaceLookup)))
}

func (a *integrationsAssembly) squadAutoDispatchEnabled(ctx context.Context) (bool, error) {
	if a.ext != nil && a.ext.squad != nil {
		return a.ext.squad.AutoDispatchEnabled(ctx)
	}
	return false, errSquadUnavailable
}

func (a *integrationsAssembly) sessionSquadRole(ctx context.Context, row session.Session) string {
	if a.ext != nil && a.ext.squad != nil {
		return a.ext.squad.SessionRole(ctx, row)
	}
	return ""
}

func (a *integrationsAssembly) resolveSquadLaunch(ctx context.Context, personaID, projectPath string) (squad.LaunchSnapshot, error) {
	if a.ext != nil && a.ext.squad != nil {
		return a.ext.squad.ResolveLaunch(ctx, personaID, projectPath)
	}
	return squad.LaunchSnapshot{}, errSquadUnavailable
}

func (a *integrationsAssembly) resolveSquadSnapshot(ctx context.Context, personaID, projectPath string) (json.RawMessage, error) {
	if a.ext != nil && a.ext.squad != nil {
		return a.ext.squad.ResolveSnapshot(ctx, personaID, projectPath)
	}
	return nil, errSquadUnavailable
}

func (a *integrationsAssembly) requireSquadWorkActor(w http.ResponseWriter, r *http.Request, conversationID string) bool {
	if a.ext != nil && a.ext.squad != nil {
		return a.ext.squad.RequireWorkActor(w, r, conversationID)
	}
	httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The Session actor could not be checked.")
	return false
}
