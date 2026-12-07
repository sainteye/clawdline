package sessionfeatures

import httptransport "github.com/sainteye/clawdline/internal/transport/http"

var _ httptransport.RouteModule = (*Service)(nil)

// StaticRoutes lists the feature routes for the API contract.
func StaticRoutes() []httptransport.Route {
	var service *Service
	specs := service.Routes()
	routes := make([]httptransport.Route, 0, len(specs))
	for _, spec := range specs {
		routes = append(routes, spec.Route)
	}
	return routes
}

func (s *Service) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/intents"}, Handle: s.intentRoute},
		{Route: httptransport.Route{Method: "*", Pattern: sessionBoardRoute}, Handle: s.sessionBoardsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: sessionBoardInboxRoute}, Handle: s.sessionBoardInbox},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/orchestrator/pauses"}, Handle: s.sessionPausesRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/orchestrator/pauses/"}, Handle: s.sessionPausesRoute},
	}
}
