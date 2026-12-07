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
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/model-catalog"}, Handle: s.modelCatalogRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/notification-rules"}, Handle: s.notificationRulesRoute, Policy: httptransport.PolicyLocalOrSend("This device may read, and not change notification rules.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/personas"}, Handle: s.personasRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/push/"}, Handle: s.pushRoute, Policy: httptransport.PolicyPush},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings"}, Handle: s.settingsRoute, Policy: httptransport.PolicyLocalOnly("Only this machine's own token may change its settings.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/browser"}, Handle: s.settingsRoute, Policy: httptransport.PolicyLocalOrSend("This device may read, and not change machine settings.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/default-models"}, Handle: s.defaultModelsRoute, Policy: httptransport.PolicyLocalOrSend("This device may read, and not change default models.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/dispatch-policy"}, Handle: s.dispatchPolicySettings, Policy: httptransport.PolicyDispatchPolicy},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/integrations"}, Handle: s.integrationSettingsRoute, Policy: httptransport.PolicyLocalOrSend("This device may read, and not change work gates.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/notifications"}, Handle: s.notificationSettingsRoute, Policy: httptransport.PolicyLocalOrSend("This device may read, and not change notification preferences.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/skill"}, Handle: s.skillRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/skill/install"}, Handle: s.skillInstallRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/tool-library"}, Handle: s.toolLibraryRoute, Policy: httptransport.PolicyToolLibrary},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/tool-library/"}, Handle: s.toolLibraryRoute, Policy: httptransport.PolicyToolLibrary},
	}
}
