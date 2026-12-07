package voicecopilot

import httptransport "github.com/sainteye/clawdline/internal/transport/http"

var _ httptransport.RouteModule = (*Service)(nil)

// StaticRoutes declares the voice and copilot endpoints for contract generation.
func StaticRoutes() []httptransport.Route {
	var service *Service
	specs := service.Routes()
	routes := make([]httptransport.Route, 0, len(specs))
	for _, spec := range specs {
		routes = append(routes, spec.Route)
	}
	return routes
}

// Routes registers voice and copilot endpoints with their gate policies.
func (s *Service) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/voice"}, Handle: s.voiceSettingsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/copilot"}, Handle: s.copilotSettingsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice"}, Handle: s.voiceRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-session"}, Handle: s.copilotSessionRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-live"}, Handle: s.copilotLiveRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-briefing"}, Handle: s.copilotBriefingRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-decide"}, Handle: s.copilotDecideRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-recap"}, Handle: s.copilotRecapRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-question"}, Handle: s.copilotQuestionRequestRoute},
		{Route: httptransport.Route{Method: "*", Pattern: copilotGitHubChangesPath}, Handle: s.copilotGitHubChangesRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-journal"}, Handle: s.copilotJournalRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-work"}, Handle: s.copilotWorkRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/language"}, Handle: s.voiceLanguageRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/live-transcription"}, Handle: s.voiceLiveTranscriptionRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/preview"}, Handle: s.voicePreviewRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/source"}, Handle: s.voiceSourceRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/setup"}, Handle: s.voiceSetupRoute},
	}
}
