package projectassistants

import (
	"context"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// botAgentCaller is the Bot whose own agent is running a turn under a
// conversation id, read from the Bot host's in-memory registry. It is how a
// `clawdline` command run by that agent is attributed to the Bot.
func (s *hostRuntime) botAgentCaller(conversationID string) (projectassistanthost.AgentCaller, bool) {
	if s.botAgents != nil {
		return s.botAgents(conversationID)
	}
	s.projectAssistants.mu.RLock()
	host := s.projectAssistants.host
	s.projectAssistants.mu.RUnlock()
	if host == nil {
		return projectassistanthost.AgentCaller{}, false
	}
	return host.AgentCaller(conversationID)
}

func (s *runtimeState) BrokerBotAgent(_ context.Context, conversationID string) (botsvc.BotCaller, bool) {
	bot, ok := s.hostRuntime().botAgentCaller(conversationID)
	return brokerBotCaller(bot, ok)
}

func (s *runtimeState) BrokerBotCallbackAgent(bindingID string) (botsvc.BotCaller, bool) {
	s.projectAssistants.mu.RLock()
	host := s.projectAssistants.host
	s.projectAssistants.mu.RUnlock()
	bot, ok := host.CallbackAgent(bindingID)
	return brokerBotCaller(bot, ok)
}

func brokerBotCaller(bot projectassistanthost.AgentCaller, ok bool) (botsvc.BotCaller, bool) {
	if !ok {
		return botsvc.BotCaller{}, false
	}
	return botsvc.BotCaller{Key: bot.Key, Name: bot.Name, Assistant: bot.Assistant, Directory: bot.Directory, PeerRequest: bot.PeerRequest,
		Fence: bot.Fence, TurnID: bot.TurnID, TurnAlive: bot.TurnAlive, Dispatch: bot.Dispatch}, true
}

// BotImageOutputs returns only the publisher bound to this Bot's current turn.
func (s *runtimeState) BotImageOutputs(conversation string) (app.OutputTools, bool) {
	bot, ok := s.hostRuntime().botAgentCaller(conversation)
	return bot.Outputs, ok
}

// LookupDispatchBot reads names and appearances for older Session dispatch rows.
func (s *runtimeState) LookupDispatchBot(ctx context.Context, key pa.BotKey) (pa.Bot, error) {
	return projectassistantstore.New(s.Store.ProjectAssistantReader()).MemoryBot(ctx, key)
}

// WorkReviewSettled checks whether the Bot has finished reviewing linked work.
func (s *runtimeState) WorkReviewSettled(ctx context.Context, link pa.WorkLink, requested bool) bool {
	p := &s.projectAssistants
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	return h != nil && h.WorkReviewSettled(ctx, link, requested)
}

// DecisionAuthority resolves the Bot's own decision card for work attribution.
func (s *runtimeState) DecisionAuthority(ctx context.Context, conversation, offerID string, maxAge time.Duration) (pa.DecisionAuthority, error) {
	p := &s.projectAssistants
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil {
		return pa.DecisionAuthority{}, errors.New("the Bot host is not running")
	}
	return h.DecisionAuthority(ctx, conversation, offerID, maxAge)
}

// DiscoverModels runs the ACP probe in the machine's dedicated catalog workspace.
func (s *runtimeState) DiscoverModels(ctx context.Context, agent string) (pa.ConfigurationCatalog, error) {
	p := &s.projectAssistants
	p.mu.RLock()
	h, allowed, machine := p.host, p.allowed, p.machine
	p.mu.RUnlock()
	if h == nil || !allowed {
		return pa.ConfigurationCatalog{}, paHTTPFailure(pa.Disabled, "model_catalog_bots")
	}
	bot := pa.ModelCatalogBot(machine, pa.Agent(agent))
	workspace, err := (projectAssistantProjects{s}).personalWorkspace(pa.ProjectSelection{MachineID: machine, ProjectID: bot.Project.ProjectID}, true)
	if err != nil {
		return pa.ConfigurationCatalog{}, err
	}
	return h.DiscoverModels(ctx, pa.Agent(agent), workspace.Directory)
}
