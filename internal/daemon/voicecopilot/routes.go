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
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/voice"}, Handle: s.voiceSettingsRoute, Policy: httptransport.PolicyLocalOrSend("This device may read, and not change voice settings.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/copilot"}, Handle: s.copilotSettingsRoute, Policy: httptransport.PolicyLocalOrSend("This device may read, and not change the voice copilot settings.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice"}, Handle: s.voiceRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-session"}, Handle: s.copilotSessionRoute, Policy: httptransport.PolicyLocalOrSend("This device may not start a voice copilot call.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-live"}, Handle: s.copilotLiveRoute, Policy: httptransport.PolicyLocalOrSend("This device may not start a voice copilot call.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-briefing"}, Handle: s.copilotBriefingRoute, Policy: httptransport.PolicyLocalOrSend("This device may not start a voice copilot call.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-decide"}, Handle: s.copilotDecideRoute, Policy: httptransport.PolicyLocalOrSend("This device may not start a voice copilot call.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-recap"}, Handle: s.copilotRecapRoute, Policy: httptransport.PolicyLocalOrSend("This device may not start a voice copilot call.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-question"}, Handle: s.copilotQuestionRequestRoute, Policy: httptransport.PolicyLocalOrSend("This device may not start a voice copilot call.")},
		{Route: httptransport.Route{Method: "*", Pattern: copilotGitHubChangesPath}, Handle: s.copilotGitHubChangesRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-journal"}, Handle: s.copilotJournalRoute, Policy: httptransport.PolicyLocalOrSend("This device may not start a voice copilot call.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/copilot-work"}, Handle: s.copilotWorkRoute, Policy: httptransport.PolicyLocalOrSend("This device may not start a voice copilot call.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/language"}, Handle: s.voiceLanguageRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/live-transcription"}, Handle: s.voiceLiveTranscriptionRoute, Policy: httptransport.PolicyLocalOrSend("This device may not start OpenAI voice transcription.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/preview"}, Handle: s.voicePreviewRoute, Policy: httptransport.PolicyLocalOrSend("This device may not preview voice transcription.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/source"}, Handle: s.voiceSourceRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/voice/setup"}, Handle: s.voiceSetupRoute, Policy: httptransport.PolicyLocalOnly("Only this machine's own token may install its voice model.")},
	}
}
