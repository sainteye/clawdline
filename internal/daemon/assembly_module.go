package daemon

import (
	"context"
	"errors"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/computer"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (part *productAssembly) sessionFeaturesHooks() *daemonports.SessionFeaturesHooks {
	s := part.server
	if s.ext == nil {
		return &daemonports.SessionFeaturesHooks{}
	}
	return &s.ext.sessionFeatures
}

func (part *productAssembly) workHooks() *daemonports.WorkV2Hooks {
	s := part.server
	if s.ext == nil {
		return &daemonports.WorkV2Hooks{}
	}
	return &s.ext.work
}

func (part *productAssembly) configOpsHooks() *daemonports.ConfigOpsHooks {
	s := part.server
	if s.ext == nil {
		return &daemonports.ConfigOpsHooks{}
	}
	return &s.ext.configOps
}

// StartVoiceWork provides the daemon lifetime to the registered voice worker.
func (part *productAssembly) StartVoiceWork(ctx context.Context) {
	s := part.server
	if s.ext != nil && s.ext.startVoiceWork != nil {
		s.ext.startVoiceWork(ctx)
	}
}

func (part *productAssembly) browserService() daemonports.BrowserService {
	s := part.server
	if s.ext == nil {
		return nil
	}
	return s.ext.browser
}

// CloseComputer stops the computer driver if a ComputerService was wired.
func (part *productAssembly) CloseComputer() error {
	s := part.server
	if s.ext != nil && s.ext.computer != nil {
		return s.ext.computer.Close()
	}
	return nil
}

// SetComputerBotLiveness registers how a Bot actor's turn is judged live.
func (part *productAssembly) SetComputerBotLiveness(check func(computer.Actor) bool) {
	s := part.server
	if s.ext != nil && s.ext.computer != nil {
		s.ext.computer.SetBotLiveness(check)
	}
}

var errSquadUnavailable = errors.New("squad runtime is not attached")

// BindSquadRuntime attaches the daemon's squad callbacks before serving requests.
func (part *productAssembly) BindSquadRuntime(runtime daemonports.SquadRuntime) {
	s := part.server
	s.ext.squad = runtime
}

func (part *productAssembly) squadRuntime() daemonports.SquadRuntime {
	s := part.server
	if s.ext == nil {
		return nil
	}
	return s.ext.squad
}

func (part *productAssembly) squadCatalog(ctx context.Context) (squad.Catalog, error) {
	s := part.server
	if squad := s.squadRuntime(); squad != nil {
		return squad.Catalog(ctx)
	}
	return squad.Catalog{}, errSquadUnavailable
}

func (part *productAssembly) squadListedPlaces(ctx context.Context) []projects.Place {
	s := part.server
	return s.listProjectPlaces(s.liveDirectories(ctx), int(httptransport.CapacityLimit(capacity.SquadPlaceLookup)))
}

func (part *productAssembly) squadAutoDispatchEnabled(ctx context.Context) (bool, error) {
	s := part.server
	if squad := s.squadRuntime(); squad != nil {
		return squad.AutoDispatchEnabled(ctx)
	}
	return false, errSquadUnavailable
}

func (part *productAssembly) sessionSquadRole(ctx context.Context, row session.Session) string {
	s := part.server
	if squad := s.squadRuntime(); squad != nil {
		return squad.SessionRole(ctx, row)
	}
	return ""
}
