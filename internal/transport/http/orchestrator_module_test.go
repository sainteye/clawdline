package http

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
)

// BuildOrchestratorTestModule is supplied by the external test package so
// transport fixtures can keep using their stub terminal hosts and real routes.
var BuildOrchestratorTestModule func(*Server, config.Config) RouteModule

func mountOrchestratorTest(s *Server) {
	WithRouteModule(BuildOrchestratorTestModule(s, s.cfg))(s)
}

func orchestratorTestHandler(t *testing.T, s *Server, pattern string) http.HandlerFunc {
	t.Helper()
	if s.orchestratorHooks().WorkflowRetired == nil {
		mountOrchestratorTest(s)
	}
	for _, rt := range s.routeTable() {
		if rt.Pattern == pattern {
			return rt.handle
		}
	}
	t.Fatalf("missing route %s", pattern)
	return nil
}

func (s *Server) brokerSessionRoute(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(routePath(r), "/v1/orchestrator/sessions/")
	id, action, _ := strings.Cut(rest, "/")
	s.ServeOrchestratorSessionSubroute(w, r, decodeSegment(id), action)
}
