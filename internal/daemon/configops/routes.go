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
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/dispatch-policy"}, Handle: s.dispatchPolicySettings, Policy: httptransport.PolicyDispatchPolicy},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/settings/integrations"}, Handle: s.integrationSettingsRoute, Policy: httptransport.PolicyLocalOrSend("This device may read, and not change work gates.")},
	}
}
