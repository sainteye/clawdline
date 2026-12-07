package sessions

import (
	"net/http"

	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

var _ httptransport.RouteModule = (*Service)(nil)
var _ daemonports.SessionService = (*Service)(nil)

// StaticRoutes lists the module's existing patterns for the API contract.
func StaticRoutes() []httptransport.Route {
	specs := (&Service{}).Routes()
	routes := make([]httptransport.Route, 0, len(specs))
	for _, spec := range specs {
		routes = append(routes, spec.Route)
	}
	return routes
}

func (s *Service) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/sessions"}, Handle: s.ServeSessions, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/sessions/"}, Handle: s.sessionRoute, Policy: httptransport.PolicySessions},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/transcript"}, Handle: s.ServeTranscript, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/artifacts/images"}, Handle: s.artifactRoutes.imagesRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/artifacts/images/"}, Handle: s.artifactRoutes.imageRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/snippets"}, Handle: s.snippetRoutes.snippetsRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/snippets/"}, Handle: s.snippetRoutes.snippetRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/terminals"}, Handle: s.terminalsRoute, Policy: httptransport.PolicyReadOnlyWrite},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/terminals/"}, Handle: s.terminalRoute, Policy: httptransport.PolicyReadOnlyWrite},
		{Route: httptransport.Route{Method: "*", Pattern: "/reports/"}, Handle: s.reportRoute, Policy: httptransport.PolicyDeviceDefault},
	}
}

func (s *Service) sessionRoute(w http.ResponseWriter, r *http.Request) {
	if s.runtime.AdmitSession != nil && !s.runtime.AdmitSession(w, r) {
		return
	}
	if s.restorableRoute(w, r) || s.archivedRoute(w, r) {
		return
	}
	if s.runtime.RefuseShell != nil && s.runtime.RefuseShell(w, r) {
		return
	}
	if sessionID, shellID, ok := shellPath(r); ok {
		s.sessionShellRoute(w, r, sessionID, shellID)
		return
	}
	if id, ok := screenPath(r); ok {
		s.sessionScreenRoute(w, r, id)
		return
	}
	if id, ok := focusPath(r); ok {
		s.sessionFocusRoute(w, r, id)
		return
	}
	if id, file, ok := outputPath(r); ok {
		s.sessionOutputs(w, r, id, file)
		return
	}
	if id, ok := infoPath(r); ok {
		s.ServeSessionInfo(w, r, id)
		return
	}
	if s.runtime.HandleSessionExtension != nil && s.runtime.HandleSessionExtension(w, r) {
		return
	}
	if id, ok := daemonports.SessionVerbIs(r, "native-terminal", http.MethodGet); ok {
		s.nativeTerminalScreen(w, r, id)
		return
	}
	if s.runtime.SessionFallback != nil {
		s.runtime.SessionFallback(w, r)
		return
	}
	s.sessionAction(w, r)
}
