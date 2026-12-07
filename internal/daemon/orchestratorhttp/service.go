// Package orchestratorhttp is the coordination plane's HTTP feature: file
// waits, the completion ledger's manual path and detached tasks under
// /v1/orchestrator. It is mounted as a httptransport.RouteModule and does not
// depend on *httptransport.Server.
package orchestratorhttp

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Runtime is what the composition root binds once the transport Server exists.
// A missing broker fails closed with a store_unavailable refusal.
type Runtime struct {
	Broker  *orchestrator.Broker
	TaskRow func(context.Context, orchestrator.Record) contract.BrokerTask
}

// Service owns the moved /v1/orchestrator coordination routes.
type Service struct {
	mu sync.Mutex
	rt Runtime
}

// New constructs the orchestrator HTTP module with an optional initial runtime.
func New(rt Runtime) *Service { return &Service{rt: rt} }

// BindRuntime attaches the broker and task-row projection. Zero-valued fields
// keep the current hook.
func (s *Service) BindRuntime(rt Runtime) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rt.Broker != nil {
		s.rt.Broker = rt.Broker
	}
	if rt.TaskRow != nil {
		s.rt.TaskRow = rt.TaskRow
	}
}

func (s *Service) snapshot() Runtime {
	if s == nil {
		return Runtime{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rt
}

func (s *Service) broker() *orchestrator.Broker { return s.snapshot().Broker }

func (s *Service) taskRow(ctx context.Context, r orchestrator.Record) contract.BrokerTask {
	if f := s.snapshot().TaskRow; f != nil {
		return f(ctx, r)
	}
	return contract.BrokerTask{ID: r.ID, State: contract.TaskState(r.State), Title: r.Title}
}

// errNoBroker is reported when a route runs before BindRuntime attached a broker.
var errNoBroker = errors.New("orchestrator broker is not attached")

// attached wraps a handler so it refuses while no broker is bound.
func (s *Service) attached(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.broker() == nil {
			httptransport.WriteRawRefusal(w, http.StatusServiceUnavailable, "store_unavailable", errNoBroker.Error())
			return
		}
		h(w, r)
	}
}

// Routes returns every moved coordination route with its gate policy.
func (s *Service) Routes() []httptransport.RouteSpec {
	r := func(pattern string, h http.HandlerFunc) httptransport.RouteSpec {
		return httptransport.RouteSpec{Route: httptransport.Route{Method: "*", Pattern: pattern},
			Handle: s.attached(h), Policy: httptransport.PolicyOrchestrator}
	}
	return []httptransport.RouteSpec{
		r("/v1/orchestrator/waits", s.waitsRoute),
		r("/v1/orchestrator/waits/", s.waitsRoute),
		r("/v1/orchestrator/completions", s.completionsRoute),
		r("/v1/orchestrator/completions/", s.completionsRoute),
		r("/v1/orchestrator/detached-tasks", s.brokerDetached),
	}
}

// StaticRoutes declares the module's routes for contract generation and verification.
func StaticRoutes() []httptransport.Route {
	var nilSvc *Service
	specs := nilSvc.Routes()
	out := make([]httptransport.Route, 0, len(specs))
	for _, sp := range specs {
		out = append(out, sp.Route)
	}
	return out
}
