package daemon

import (
	"context"
	"errors"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func sessionFeaturesHooks(s *Server) *daemonports.SessionFeaturesHooks {
	if s.ext == nil {
		return &daemonports.SessionFeaturesHooks{}
	}
	return &s.ext.sessionFeatures
}

func workHooks(s *Server) *daemonports.WorkV2Hooks {
	if s.ext == nil {
		return &daemonports.WorkV2Hooks{}
	}
	return &s.ext.work
}

func configOpsHooks(s *Server) *daemonports.ConfigOpsHooks {
	if s.ext == nil {
		return &daemonports.ConfigOpsHooks{}
	}
	return &s.ext.configOps
}

// StartVoiceWork provides the daemon lifetime to the registered voice worker.
func (s *Server) StartVoiceWork(ctx context.Context) {
	if s.ext != nil && s.ext.startVoiceWork != nil {
		s.ext.startVoiceWork(ctx)
	}
}

func browserService(s *Server) daemonports.BrowserService {
	if s.ext == nil {
		return nil
	}
	return s.ext.browser
}

// CloseComputer stops the computer driver if a ComputerService was wired.
func (s *Server) CloseComputer() error {
	if s.ext != nil && s.ext.computer != nil {
		return s.ext.computer.Close()
	}
	return nil
}

var errSquadUnavailable = errors.New("squad runtime is not attached")

// BindSquadRuntime attaches the daemon's squad callbacks before serving requests.
func BindSquadRuntime(s *Server, runtime daemonports.SquadRuntime) {
	s.ext.squad = runtime
}

func squadRuntime(s *Server) daemonports.SquadRuntime {
	if s.ext == nil {
		return nil
	}
	return s.ext.squad
}

func squadCatalog(s *Server, ctx context.Context) (squad.Catalog, error) {
	if squad := squadRuntime(s); squad != nil {
		return squad.Catalog(ctx)
	}
	return squad.Catalog{}, errSquadUnavailable
}

func squadListedPlaces(s *Server, ctx context.Context) []projects.Place {
	return listProjectPlaces(s, liveDirectories(s, ctx), int(httptransport.CapacityLimit(capacity.SquadPlaceLookup)))
}

func squadAutoDispatchEnabled(s *Server, ctx context.Context) (bool, error) {
	if squad := squadRuntime(s); squad != nil {
		return squad.AutoDispatchEnabled(ctx)
	}
	return false, errSquadUnavailable
}

func sessionSquadRole(s *Server, ctx context.Context, row session.Session) string {
	if squad := squadRuntime(s); squad != nil {
		return squad.SessionRole(ctx, row)
	}
	return ""
}
