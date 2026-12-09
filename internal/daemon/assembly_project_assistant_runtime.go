package daemon

import (
	"context"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/app/ports"
	bh "github.com/sainteye/clawdline/internal/domain/botroutinehooks"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// BootProjectAssistants installs the native shell resolver and starts the Bot host.
func (s *Server) BootProjectAssistants(ctx context.Context, env ports.BotShellEnvironment) error {
	if s.ext != nil && s.ext.projectAssistants != nil {
		return s.ext.projectAssistants.BootProjectAssistants(ctx, env)
	}
	return nil
}

// StopProjectAssistants closes the Bot host while preserving unresolved cleanup.
func (s *Server) StopProjectAssistants(ctx context.Context) error {
	if s.ext != nil && s.ext.projectAssistants != nil {
		return s.ext.projectAssistants.StopProjectAssistants(ctx)
	}
	return nil
}

// StartBotNetwork attaches the Bot network to one authenticated Cloud generation.
func (s *Server) StartBotNetwork(ctx context.Context, socket *adaptercloud.Transport) <-chan struct{} {
	if s.ext != nil && s.ext.projectAssistants != nil {
		return s.ext.projectAssistants.StartBotNetwork(ctx, socket)
	}
	return finishedBotWorker()
}

// StartBotRoutineHooks attaches routine deliveries to one authenticated Cloud generation.
func (s *Server) StartBotRoutineHooks(ctx context.Context, id bh.Identity, cloud bh.Cloud) <-chan struct{} {
	if s.ext != nil && s.ext.projectAssistants != nil {
		return s.ext.projectAssistants.StartBotRoutineHooks(ctx, id, cloud)
	}
	return finishedBotWorker()
}

func finishedBotWorker() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

func (a *integrationsAssembly) setProjectAssistantSettings(ctx context.Context, f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	if a.ext != nil && a.ext.projectAssistants != nil {
		return a.ext.projectAssistants.SetProjectAssistantSettings(ctx, f, changes)
	}
	if _, changed := changes["project_assistants_enabled"]; changed {
		return nextconfig.Values{}, &pa.Failure{Code: pa.Unsupported, Field: "project_assistants_enabled"}
	}
	if a.ext != nil && a.ext.browser != nil {
		return a.ext.browser.SetSettings(f, changes)
	}
	return f.Set(changes)
}

func (a *integrationsAssembly) botShellObservation() ports.BotShellObservation {
	if a.ext != nil && a.ext.projectAssistants != nil {
		return a.ext.projectAssistants.BotShellObservation()
	}
	return ports.BotShellObservation{}
}

func (a *integrationsAssembly) botShellState() ports.BotShellState {
	return a.botShellObservation().State
}
