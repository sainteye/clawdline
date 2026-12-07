package http

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
)

// BuildOrchestratorTestModule is supplied by the external test package so
// transport fixtures can keep using their stub terminal hosts and real routes.
var BuildOrchestratorTestModule func(*Server, config.Config) RouteModule

// Constructors from the same module the daemon binds, exposed to white-box
// transport fixtures through the external test package.
var MakeOrchestratorTestBroker func(*Server, config.Config) *orchestrator.Broker
var OrchestratorTestSettings func(string) orchestrator.SettingsPolicyPort
var OrchestratorTestProcesses orchestrator.ProcessPort
var OrchestratorTestTaskRow func(context.Context, *Server, orchestrator.Record) contract.BrokerTask

func newBroker(s *Server) *orchestrator.Broker {
	return MakeOrchestratorTestBroker(s, s.cfg)
}

func mountOrchestratorTest(s *Server) {
	if s.orchestratorHooks().WorkflowRetired == nil {
		WithRouteModule(BuildOrchestratorTestModule(s, s.cfg))(s)
	}
}

func newOrchestratorTestServer(cfg config.Config, opts ...Option) (*Server, error) {
	s, err := New(cfg, opts...)
	if err != nil {
		return nil, err
	}
	s.broker = newBroker(s)
	mountOrchestratorTest(s)
	return s, nil
}

func orchestratorTestHandler(t testing.TB, s *Server, pattern string) http.HandlerFunc {
	t.Helper()
	mountOrchestratorTest(s)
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
