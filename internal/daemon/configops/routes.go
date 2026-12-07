package configops

import httptransport "github.com/sainteye/clawdline/internal/transport/http"

var _ httptransport.RouteModule = (*Service)(nil)

// StaticRoutes declares the configuration endpoints for contract generation.
func StaticRoutes() []httptransport.Route {
	var service *Service
	specs := service.Routes()
	routes := make([]httptransport.Route, 0, len(specs))
	for _, spec := range specs {
		routes = append(routes, spec.Route)
	}
	return routes
}

// Routes registers configuration endpoints with their gate policies.
func (s *Service) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/model-catalog"}, Handle: s.modelCatalogRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/notification-rules"}, Handle: s.notificationRulesRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/personas"}, Handle: s.personasRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/push/"}, Handle: s.pushRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings"}, Handle: s.settingsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/browser"}, Handle: s.settingsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/default-models"}, Handle: s.defaultModelsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/dispatch-policy"}, Handle: s.dispatchPolicySettings},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/integrations"}, Handle: s.integrationSettingsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/notifications"}, Handle: s.notificationSettingsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/skill"}, Handle: s.skillRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/skill/install"}, Handle: s.skillInstallRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/tool-library"}, Handle: s.toolLibraryRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/tool-library/"}, Handle: s.toolLibraryRoute},
	}
}
