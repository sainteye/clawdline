package cloudhttp

import httptransport "github.com/sainteye/clawdline/internal/transport/http"

var _ httptransport.RouteModule = (*Service)(nil)

// StaticRoutes declares the Cloud and Remote endpoints for contract generation.
func StaticRoutes() []httptransport.Route {
	var service *Service
	specs := service.Routes()
	routes := make([]httptransport.Route, 0, len(specs))
	for _, spec := range specs {
		routes = append(routes, spec.Route)
	}
	return routes
}

// Routes registers Cloud and Remote endpoints with their gate policies.
func (s *Service) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{
		// What the line to app.clawdline.com is doing (cloud.go). This machine's
		// own token only.
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/status"}, Handle: s.cloudStatusRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/peer/send"}, Handle: s.cloudPeerSendRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/peer/control"}, Handle: s.cloudPeerControlRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/peer/inbox"}, Handle: s.cloudPeerInboxRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/peer/outbox/"}, Handle: s.cloudPeerOutboxRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/remote/machines"}, Handle: s.remoteMachinesRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/remote/inspect"}, Handle: s.remoteInspectRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/remote/inbox/"}, Handle: s.remoteInboxRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/remote/tasks"}, Handle: s.remoteTasksRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/remote/tasks/"}, Handle: s.remoteTaskRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/viewer/machines"}, Handle: s.cloudViewerRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/viewer/sessions"}, Handle: s.cloudViewerRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/viewer/detail"}, Handle: s.cloudViewerRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/viewer/actions"}, Handle: s.cloudViewerRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/viewer/receipts"}, Handle: s.cloudViewerRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/login"}, Handle: s.cloudLoginRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/enabled"}, Handle: s.cloudEnabledRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/commands"}, Handle: s.cloudCommandsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/direct"}, Handle: s.cloudDirectRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/direct/local-network"}, Handle: s.cloudDirectLocalNetworkRoute},
		// Pairing a browser with this machine, and throwing one out again. Same rule:
		// this machine's own token, because the first of them answers a link that
		// hands over the account key.
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/pairing"}, Handle: s.cloudPairingRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/pairing/offer"}, Handle: s.cloudPairingOfferRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/pairing/identity"}, Handle: s.cloudIdentityPairingRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/pairing/identity/decision"}, Handle: s.cloudIdentityPairingDecisionRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/pairing/agent"}, Handle: s.cloudPairingAgentRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/pairing/agent/"}, Handle: s.cloudPairingAgentTaskRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/browser-invites"}, Handle: s.cloudBrowserInvitesRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/browser-invites/"}, Handle: s.cloudBrowserInviteRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/devices/revoke"}, Handle: s.cloudDeviceRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/devices/grant"}, Handle: s.cloudViewerScopeRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/cloud/keys/rotate"}, Handle: s.cloudRotateRoute},
	}
}
