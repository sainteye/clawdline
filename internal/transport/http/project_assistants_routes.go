package http

func (s *Server) projectAssistantRoutes() []route {
	return []route{
		{Route{"*", "/v1/settings/project-assistants"}, s.projectAssistantSettingsRoute},
		{Route{"POST", "/v1/bot-network/consents/"}, s.botNetworkConsentRoute},
		{Route{"*", "/v1/project-assistants"}, s.projectAssistantsRoute},
		{Route{"*", "/v1/project-assistants/"}, s.projectAssistantsRoute},
		{Route{"POST", "/hooks/routines/"}, s.routineHooksRoute},
		{Route{"*", "/v1/project-assistants/status"}, s.projectAssistantsRoute},
		{Route{"*", "/v1/project-assistants/shared-settings"}, s.projectAssistantSharedSettingsRoute},
		{Route{"GET", "/v1/project-assistants/roster-events"}, s.projectAssistantsRoute},
		{Route{"GET", "/v1/project-assistants/first-run"}, s.projectAssistantFirstRun},
		{Route{"*", "/v1/project-assistant-targets"}, s.projectAssistantTargetsRoute},
		{Route{"*", "/v1/project-assistant-floors"}, s.projectAssistantFloorsRoute},
		{Route{"GET", "/v1/project-assistant-message-search"}, s.projectAssistantMessageSearchRoute},
		{Route{"*", "/v1/project-assistant-shared-settings"}, s.projectAssistantMachineSettingsRoute},
		{Route{"*", "/v1/project-assistant-charters"}, s.projectAssistantChartersRoute},
		{Route{"*", "/v1/project-assistant-charters/"}, s.projectAssistantChartersRoute},
		{Route{"*", "/v1/orchestrator/bot-messages"}, s.sessionBotMessages},
		{Route{"*", sessionBotsPath}, s.sessionBots},
	}
}
