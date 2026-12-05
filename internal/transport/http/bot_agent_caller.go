package http

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
)

// botAgentCaller is the Bot whose own agent is running a turn under a
// conversation id, read from the Bot host's in-memory registry. It is how a
// `clawdline` command run by that agent is attributed to the Bot.
func (s *Server) botAgentCaller(conversationID string) (projectassistanthost.AgentCaller, bool) {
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

func (s *Server) brokerBotAgent(_ context.Context, conversationID string) (orchestrator.BotCaller, bool) {
	bot, ok := s.botAgentCaller(conversationID)
	if !ok {
		return orchestrator.BotCaller{}, false
	}
	return orchestrator.BotCaller{Key: bot.Key, Name: bot.Name, Assistant: bot.Assistant, Directory: bot.Directory, PeerRequest: bot.PeerRequest,
		Fence: bot.Fence, TurnID: bot.TurnID, TurnAlive: bot.TurnAlive, Dispatch: bot.Dispatch}, true
}
