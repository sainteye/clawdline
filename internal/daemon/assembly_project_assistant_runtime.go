package daemon

import (
	"context"
	"errors"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	bh "github.com/sainteye/clawdline/internal/domain/botroutinehooks"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (part *productAssembly) projectAssistantRuntime() daemonports.ProjectAssistantRuntime {
	s := part.server
	if s.ext == nil {
		return nil
	}
	return s.ext.projectAssistants
}

// BootProjectAssistants installs the native shell resolver and starts the Bot host.
func (part *productAssembly) BootProjectAssistants(ctx context.Context, env ports.BotShellEnvironment) error {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.BootProjectAssistants(ctx, env)
	}
	return nil
}

// StartProjectAssistants applies the current persisted setting.
func (part *productAssembly) StartProjectAssistants(ctx context.Context) error {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.StartProjectAssistants(ctx)
	}
	return nil
}

// StopProjectAssistants closes the Bot host while preserving unresolved cleanup.
func (part *productAssembly) StopProjectAssistants(ctx context.Context) error {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.StopProjectAssistants(ctx)
	}
	return nil
}

// StartBotNetwork attaches the Bot network to one authenticated Cloud generation.
func (part *productAssembly) StartBotNetwork(ctx context.Context, socket *adaptercloud.Transport) <-chan struct{} {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.StartBotNetwork(ctx, socket)
	}
	return finishedBotWorker()
}

// StartBotRoutineHooks attaches routine deliveries to one authenticated Cloud generation.
func (part *productAssembly) StartBotRoutineHooks(ctx context.Context, id bh.Identity, cloud bh.Cloud) <-chan struct{} {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.StartBotRoutineHooks(ctx, id, cloud)
	}
	return finishedBotWorker()
}

func finishedBotWorker() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

func (part *productAssembly) setProjectAssistantSettings(ctx context.Context, f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.SetProjectAssistantSettings(ctx, f, changes)
	}
	if _, changed := changes["project_assistants_enabled"]; changed {
		return nextconfig.Values{}, &pa.Failure{Code: pa.Unsupported, Field: "project_assistants_enabled"}
	}
	return s.setBrowserAwareSettings(f, changes)
}

func (part *productAssembly) botShellObservation() ports.BotShellObservation {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.BotShellObservation()
	}
	return ports.BotShellObservation{}
}

func (part *productAssembly) botIdentity() (adaptercloud.Identity, error) {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.Identity()
	}
	return adaptercloud.Identity{}, errors.New("Bot identity unavailable")
}

func (part *productAssembly) brokerBotAgent(ctx context.Context, conversation string) (orchestrator.BotCaller, bool) {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.BrokerBotAgent(ctx, conversation)
	}
	return orchestrator.BotCaller{}, false
}

func (part *productAssembly) botImageOutputs(conversation string) (app.OutputTools, bool) {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.BotImageOutputs(conversation)
	}
	return nil, false
}

func (part *productAssembly) lookupDispatchBot(ctx context.Context, key pa.BotKey) (pa.Bot, error) {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.LookupDispatchBot(ctx, key)
	}
	return pa.Bot{}, errors.New("Bot registry unavailable")
}

func (part *productAssembly) botReplyLanguage() string {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.BotReplyLanguage()
	}
	return s.productLanguage()
}
