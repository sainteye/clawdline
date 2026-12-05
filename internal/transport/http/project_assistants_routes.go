package http

func (s *Server) projectAssistantRoutes() []route {
	return []route{
		{Route{"*", "/v1/settings/project-assistants"}, s.projectAssistantSettingsRoute, policyLocalOnly("Only this machine's own token may change its settings.")},
		{Route{"POST", "/v1/bot-network/consents/"}, s.botNetworkConsentRoute, policyDeviceDefault},
		{Route{"*", "/v1/project-assistants"}, s.projectAssistantsRoute, policyDeviceDefault},
		{Route{"*", "/v1/project-assistants/"}, s.projectAssistantsRoute, policyProjectAssistants},
		{Route{"POST", "/hooks/routines/"}, s.routineHooksRoute, policyDeviceDefault},
		{Route{"*", "/v1/project-assistants/status"}, s.projectAssistantsRoute, policyDeviceDefault},
		{Route{"*", "/v1/project-assistants/shared-settings"}, s.projectAssistantSharedSettingsRoute, policyDeviceDefault},
		{Route{"GET", "/v1/project-assistants/roster-events"}, s.projectAssistantsRoute, policyDeviceDefault},
		{Route{"GET", "/v1/project-assistants/first-run"}, s.projectAssistantFirstRun, policyDeviceDefault},
		{Route{"*", "/v1/project-assistant-targets"}, s.projectAssistantTargetsRoute, policyDeviceDefault},
		{Route{"*", "/v1/project-assistant-floors"}, s.projectAssistantFloorsRoute, policyDeviceDefault},
		{Route{"GET", "/v1/project-assistant-message-search"}, s.projectAssistantMessageSearchRoute, policyDeviceDefault},
		{Route{"*", "/v1/project-assistant-shared-settings"}, s.projectAssistantMachineSettingsRoute, policyDeviceDefault},
		{Route{"*", "/v1/project-assistant-charters"}, s.projectAssistantChartersRoute, policyDeviceDefault},
		{Route{"*", "/v1/project-assistant-charters/"}, s.projectAssistantChartersRoute, policyChartersSubtree},
		{Route{"*", "/v1/orchestrator/bot-messages"}, s.sessionBotMessages, policyOrchestrator},
		{Route{"*", sessionBotsPath}, s.sessionBots, policyOrchestrator},
	}
}
