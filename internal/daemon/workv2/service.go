// Package workv2 serves the Board compatibility, to-do, participation and
// human intervention HTTP endpoints.
package workv2

import (
	"net/http"

	boardstore "github.com/sainteye/clawdline/internal/adapters/board"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Runtime supplies the daemon-owned dependencies for the work routes.
type Runtime = httptransport.WorkRuntime

// Service owns the extracted work handlers and their participation state.
type Service struct {
	runtime       Runtime
	settings      *boardstore.Settings
	participation *app.Participation
}

var _ httptransport.RouteModule = (*Service)(nil)

// New constructs the work module for the daemon state directory.
func New(dir string) *Service {
	return &Service{settings: boardstore.OpenSettings(dir)}
}

// BindRuntime attaches the live dependencies before requests are served.
func (s *Service) BindRuntime(rt Runtime) {
	s.runtime = rt
	board := rt.Board
	if board == nil {
		board = app.NewWorkBoard(rt.Store)
		board.OpenLimit = httptransport.CapacityLimit(capacity.WorkOpen)
	}
	p := app.NewParticipation(board)
	p.ProductLanguage = rt.ProductLanguage
	p.PushEnabled = rt.PushEnabled
	p.Push = rt.PushDecision
	p.DecisionClosed = rt.DecisionClosed
	p.ProposalLimit = httptransport.CapacityLimit(capacity.ProposalsOpen)
	p.DecisionLimit = httptransport.CapacityLimit(capacity.DecisionsOpen)
	p.DigestLimit = httptransport.CapacityLimit(capacity.WorkDigests)
	if rt.Broker != nil {
		p.Bind = rt.Broker.BindWork
	}
	s.participation = p
}

// TransportHooks supplies the callbacks for endpoints that share a transport
// subtree and for callers that project work state into other responses.
func (s *Service) TransportHooks() httptransport.WorkV2Hooks {
	return httptransport.WorkV2Hooks{
		BoardTitles:             s.BoardTitles,
		OwnBoardTitles:          s.OwnBoardTitles,
		SessionTodos:            s.SessionTodos,
		SessionTodosRead:        s.SessionTodosRead,
		HumanInterventions:      s.HumanInterventions,
		AgentHumanInterventions: s.AgentHumanInterventions,
		HeardFrom:               s.HeardFrom,
		SweepParticipation:      s.SweepParticipation,
		ProposalDiagnostics:     s.ProposalDiagnostics,
		DecisionTrace:           decisionTraceSubroute,
		LogDecisionAnswer:       LogDecisionAnswer,
	}
}

// Routes returns the directly mounted work routes and their gate policies.
func (s *Service) Routes() []httptransport.RouteSpec {
	pair := func(pattern string, handler http.HandlerFunc, policy httptransport.RoutePolicy) httptransport.RouteSpec {
		return httptransport.RouteSpec{Route: httptransport.Route{Method: "*", Pattern: pattern}, Handle: handler, Policy: policy}
	}
	return []httptransport.RouteSpec{
		pair("/v1/board", s.boardRoute, httptransport.PolicyMachineBoard),
		pair("/v1/orchestrator/proposals", s.sessionProposalsRoute, httptransport.PolicyOrchestratorProps),
		pair("/v1/orchestrator/proposals/", s.sessionProposalsRoute, httptransport.PolicyOrchestrator),
		pair("/v1/orchestrator/decisions", s.sessionDecisionsRoute, httptransport.PolicyOrchestrator),
		pair("/v1/orchestrator/decisions/", s.sessionDecisionsRoute, httptransport.PolicyOrchestrator),
		pair("/v1/work/proposals", s.workProposalsRoute, httptransport.PolicyMachineBoard),
		pair("/v1/work/proposals/", s.workProposalsRoute, httptransport.PolicyMachineBoard),
		pair("/v1/work/decisions", s.workDecisionsRoute, httptransport.PolicyMachineBoard),
		pair("/v1/work/decisions/", s.workDecisionsRoute, httptransport.PolicyMachineBoard),
		pair("/v1/work/digests", s.workDigestsRoute, httptransport.PolicyMachineBoard),
	}
}

func (s *Service) boardRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		s.boardWrite(w, r)
		return
	}
	s.boardRead(w, r)
}

// StaticRoutes supplies the work route inventory for contract generation.
func StaticRoutes() []httptransport.Route {
	var s *Service
	specs := s.Routes()
	routes := make([]httptransport.Route, 0, len(specs))
	for _, spec := range specs {
		routes = append(routes, spec.Route)
	}
	return routes
}
