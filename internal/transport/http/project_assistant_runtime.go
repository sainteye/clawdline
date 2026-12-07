package http

import (
	"context"
	"errors"
	"net/http"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	bh "github.com/sainteye/clawdline/internal/domain/botroutinehooks"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	pahttp "github.com/sainteye/clawdline/internal/transport/http/projectassistants"
)

// ProjectAssistantRuntime is the Bot authority used by core transport entry points.
type ProjectAssistantRuntime interface {
	BootProjectAssistants(context.Context, ports.BotShellEnvironment) error
	StartProjectAssistants(context.Context) error
	StopProjectAssistants(context.Context) error
	StartBotNetwork(context.Context, *adaptercloud.Transport) <-chan struct{}
	StartBotRoutineHooks(context.Context, bh.Identity, bh.Cloud) <-chan struct{}
	Identity() (adaptercloud.Identity, error)
	SetProjectAssistantSettings(context.Context, *nextconfig.File, map[string]any) (nextconfig.Values, error)
	BotShellObservation() ports.BotShellObservation
	BotReplyLanguage() string
	BrokerBotAgent(context.Context, string) (orchestrator.BotCaller, bool)
	BotImageOutputs(string) (app.OutputTools, bool)
	LookupDispatchBot(context.Context, pa.BotKey) (pa.Bot, error)
	DecisionAuthority(context.Context, string, string, time.Duration) (pa.DecisionAuthority, error)
	WorkReviewSettled(context.Context, pa.WorkLink, bool) bool
	DiscoverModels(context.Context, string) (pa.ConfigurationCatalog, error)
	BotWorkMetrics(http.ResponseWriter, *http.Request)
	RegisterToolRefusalObserver(func(string, string, string, string)) func()
}

// WithProjectAssistantRuntime connects the core entry points to the Bot module.
func WithProjectAssistantRuntime(runtime ProjectAssistantRuntime) Option {
	return func(s *Server) { s.ensureExt().projectAssistants = runtime }
}

func (s *Server) projectAssistantRuntime() ProjectAssistantRuntime {
	if s.ext == nil {
		return nil
	}
	return s.ext.projectAssistants
}

// BootProjectAssistants installs the native shell resolver and starts the Bot host.
func (s *Server) BootProjectAssistants(ctx context.Context, env ports.BotShellEnvironment) error {
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.BootProjectAssistants(ctx, env)
	}
	return nil
}

// StartProjectAssistants applies the current persisted setting.
func (s *Server) StartProjectAssistants(ctx context.Context) error {
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.StartProjectAssistants(ctx)
	}
	return nil
}

// StopProjectAssistants closes the Bot host while preserving unresolved cleanup.
func (s *Server) StopProjectAssistants(ctx context.Context) error {
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.StopProjectAssistants(ctx)
	}
	return nil
}

// StartBotNetwork attaches the Bot network to one authenticated Cloud generation.
func (s *Server) StartBotNetwork(ctx context.Context, socket *adaptercloud.Transport) <-chan struct{} {
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.StartBotNetwork(ctx, socket)
	}
	return finishedBotWorker()
}

// StartBotRoutineHooks attaches routine deliveries to one authenticated Cloud generation.
func (s *Server) StartBotRoutineHooks(ctx context.Context, id bh.Identity, cloud bh.Cloud) <-chan struct{} {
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

func (s *Server) setProjectAssistantSettings(ctx context.Context, f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.SetProjectAssistantSettings(ctx, f, changes)
	}
	if _, changed := changes["project_assistants_enabled"]; changed {
		return nextconfig.Values{}, &pa.Failure{Code: pa.Unsupported, Field: "project_assistants_enabled"}
	}
	return s.setBrowserAwareSettings(f, changes)
}

func (s *Server) botShellObservation() ports.BotShellObservation {
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.BotShellObservation()
	}
	return ports.BotShellObservation{}
}

func (s *Server) botIdentity() (adaptercloud.Identity, error) {
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.Identity()
	}
	return adaptercloud.Identity{}, errors.New("Bot identity unavailable")
}

func (s *Server) brokerBotAgent(ctx context.Context, conversation string) (orchestrator.BotCaller, bool) {
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.BrokerBotAgent(ctx, conversation)
	}
	return orchestrator.BotCaller{}, false
}

func (s *Server) botImageOutputs(conversation string) (app.OutputTools, bool) {
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.BotImageOutputs(conversation)
	}
	return nil, false
}

func (s *Server) lookupDispatchBot(ctx context.Context, key pa.BotKey) (pa.Bot, error) {
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.LookupDispatchBot(ctx, key)
	}
	return pa.Bot{}, errors.New("Bot registry unavailable")
}

func paWriteHTTPFailure(w http.ResponseWriter, err error) {
	pahttp.WriteFailure(w, err, markRefusal)
}

func (s *Server) botReplyLanguage() string {
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.BotReplyLanguage()
	}
	return s.productLanguage()
}
