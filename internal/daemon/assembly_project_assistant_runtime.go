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

func projectAssistantRuntime(s *Server) daemonports.ProjectAssistantRuntime {
	if s.ext == nil {
		return nil
	}
	return s.ext.projectAssistants
}

// BootProjectAssistants installs the native shell resolver and starts the Bot host.
func (s *Server) BootProjectAssistants(ctx context.Context, env ports.BotShellEnvironment) error {
	if bots := projectAssistantRuntime(s); bots != nil {
		return bots.BootProjectAssistants(ctx, env)
	}
	return nil
}

// StartProjectAssistants applies the current persisted setting.
func StartProjectAssistants(s *Server, ctx context.Context) error {
	if bots := projectAssistantRuntime(s); bots != nil {
		return bots.StartProjectAssistants(ctx)
	}
	return nil
}

// StopProjectAssistants closes the Bot host while preserving unresolved cleanup.
func (s *Server) StopProjectAssistants(ctx context.Context) error {
	if bots := projectAssistantRuntime(s); bots != nil {
		return bots.StopProjectAssistants(ctx)
	}
	return nil
}

// StartBotNetwork attaches the Bot network to one authenticated Cloud generation.
func (s *Server) StartBotNetwork(ctx context.Context, socket *adaptercloud.Transport) <-chan struct{} {
	if bots := projectAssistantRuntime(s); bots != nil {
		return bots.StartBotNetwork(ctx, socket)
	}
	return finishedBotWorker()
}

// StartBotRoutineHooks attaches routine deliveries to one authenticated Cloud generation.
func (s *Server) StartBotRoutineHooks(ctx context.Context, id bh.Identity, cloud bh.Cloud) <-chan struct{} {
	if bots := projectAssistantRuntime(s); bots != nil {
		return bots.StartBotRoutineHooks(ctx, id, cloud)
	}
	return finishedBotWorker()
}

func finishedBotWorker() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

func setProjectAssistantSettings(s *Server, ctx context.Context, f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	if bots := projectAssistantRuntime(s); bots != nil {
		return bots.SetProjectAssistantSettings(ctx, f, changes)
	}
	if _, changed := changes["project_assistants_enabled"]; changed {
		return nextconfig.Values{}, &pa.Failure{Code: pa.Unsupported, Field: "project_assistants_enabled"}
	}
	return setBrowserAwareSettings(s, f, changes)
}

func botShellObservation(s *Server) ports.BotShellObservation {
	if bots := projectAssistantRuntime(s); bots != nil {
		return bots.BotShellObservation()
	}
	return ports.BotShellObservation{}
}

func brokerBotAgent(s *Server, ctx context.Context, conversation string) (orchestrator.BotCaller, bool) {
	if bots := projectAssistantRuntime(s); bots != nil {
		return bots.BrokerBotAgent(ctx, conversation)
	}
	return orchestrator.BotCaller{}, false
}

func botImageOutputs(s *Server, conversation string) (app.OutputTools, bool) {
	if bots := projectAssistantRuntime(s); bots != nil {
		return bots.BotImageOutputs(conversation)
	}
	return nil, false
}

func lookupDispatchBot(s *Server, ctx context.Context, key pa.BotKey) (pa.Bot, error) {
	if bots := projectAssistantRuntime(s); bots != nil {
		return bots.LookupDispatchBot(ctx, key)
	}
	return pa.Bot{}, errors.New("Bot registry unavailable")
}

func botReplyLanguage(s *Server) string {
	if bots := projectAssistantRuntime(s); bots != nil {
		return bots.BotReplyLanguage()
	}
	return productLanguage(s)
}
