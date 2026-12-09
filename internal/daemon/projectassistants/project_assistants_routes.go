package projectassistants

import httptransport "github.com/sainteye/clawdline/internal/transport/http"

func (s *Service) Routes() []httptransport.RouteSpec {
	bots, charters := s.runtimeState.botHTTP(), s.runtimeState.charterHTTP()
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/project-assistants"}, Handle: bots.projectAssistantSettingsRoute},
		{Route: httptransport.Route{Method: "POST", Pattern: "/v1/bot-network/consents/"}, Handle: s.networkHTTP().botNetworkConsentRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistants"}, Handle: bots.projectAssistantsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistants/"}, Handle: bots.projectAssistantsRoute},
		{Route: httptransport.Route{Method: "POST", Pattern: "/hooks/routines/"}, Handle: s.networkHTTP().routineHooksRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistants/status"}, Handle: bots.projectAssistantsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistants/shared-settings"}, Handle: bots.projectAssistantSharedSettingsRoute},
		{Route: httptransport.Route{Method: "GET", Pattern: "/v1/project-assistants/roster-events"}, Handle: bots.projectAssistantsRoute},
		{Route: httptransport.Route{Method: "GET", Pattern: "/v1/project-assistants/first-run"}, Handle: bots.projectAssistantFirstRun},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistant-targets"}, Handle: bots.projectAssistantTargetsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistant-floors"}, Handle: bots.projectAssistantFloorsRoute},
		{Route: httptransport.Route{Method: "GET", Pattern: "/v1/project-assistant-message-search"}, Handle: bots.projectAssistantMessageSearchRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistant-shared-settings"}, Handle: bots.projectAssistantMachineSettingsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistant-charters"}, Handle: charters.projectAssistantChartersRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistant-charters/"}, Handle: charters.projectAssistantChartersRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/orchestrator/bot-messages"}, Handle: bots.sessionBotMessages},
		{Route: httptransport.Route{Method: "*", Pattern: sessionBotsPath}, Handle: bots.sessionBots},
	}
}
