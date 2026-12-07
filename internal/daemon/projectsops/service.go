// Package projectsops serves the Project and operations HTTP features that
// have moved out of the transport server: so far the Jira Cloud connection.
package projectsops

import httptransport "github.com/sainteye/clawdline/internal/transport/http"

// Options supplies the module's dependencies.
type Options struct {
	// Jira owns this machine's Jira Cloud sign-in. Nil means unreadable.
	Jira httptransport.JiraPort
}

// Service owns the extracted Project and operations routes. It holds no
// reference to *httptransport.Server.
type Service struct {
	jira httptransport.JiraPort
}

// New constructs a standalone module.
func New(opts Options) *Service {
	return &Service{jira: opts.Jira}
}

var _ httptransport.RouteModule = (*Service)(nil)

// StaticRoutes declares the module's endpoints for contract generation.
func StaticRoutes() []httptransport.Route {
	var service *Service
	specs := service.Routes()
	routes := make([]httptransport.Route, 0, len(specs))
	for _, spec := range specs {
		routes = append(routes, spec.Route)
	}
	return routes
}

// Routes registers the module's endpoints with their gate policies.
func (s *Service) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/integrations/jira"}, Handle: s.jiraIntegrationRoute, Policy: httptransport.PolicyLocalOrSend("This device may read, and not change the issue tracker connections.")},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/integrations/jira/projects"}, Handle: s.jiraProjectsRoute, Policy: httptransport.PolicyDeviceDefault},
	}
}
