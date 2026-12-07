package projectassistants

import httptransport "github.com/sainteye/clawdline/internal/transport/http"

func (s *Service) Routes() []httptransport.RouteSpec {
	bots, charters := s.runtimeState.botHTTP(), s.runtimeState.charterHTTP()
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/project-assistants"}, Handle: bots.projectAssistantSettingsRoute, Policy: httptransport.PolicyLocalOnly("Only this machine's own token may change its settings.")},
		{Route: httptransport.Route{Method: "POST", Pattern: "/v1/bot-network/consents/"}, Handle: s.botNetworkConsentRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistants"}, Handle: bots.projectAssistantsRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistants/"}, Handle: bots.projectAssistantsRoute, Policy: httptransport.PolicyProjectAssistants},
		{Route: httptransport.Route{Method: "POST", Pattern: "/hooks/routines/"}, Handle: s.routineHooksRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistants/status"}, Handle: bots.projectAssistantsRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistants/shared-settings"}, Handle: bots.projectAssistantSharedSettingsRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "GET", Pattern: "/v1/project-assistants/roster-events"}, Handle: bots.projectAssistantsRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "GET", Pattern: "/v1/project-assistants/first-run"}, Handle: bots.projectAssistantFirstRun, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistant-targets"}, Handle: bots.projectAssistantTargetsRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistant-floors"}, Handle: bots.projectAssistantFloorsRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "GET", Pattern: "/v1/project-assistant-message-search"}, Handle: bots.projectAssistantMessageSearchRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistant-shared-settings"}, Handle: bots.projectAssistantMachineSettingsRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistant-charters"}, Handle: charters.projectAssistantChartersRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-assistant-charters/"}, Handle: charters.projectAssistantChartersRoute, Policy: httptransport.PolicyChartersSubtree},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/orchestrator/bot-messages"}, Handle: bots.sessionBotMessages, Policy: httptransport.PolicyOrchestrator},
		{Route: httptransport.Route{Method: "*", Pattern: sessionBotsPath}, Handle: bots.sessionBots, Policy: httptransport.PolicyOrchestrator},
	}
}
