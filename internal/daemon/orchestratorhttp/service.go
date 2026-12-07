// Package orchestratorhttp serves the coordination plane's HTTP routes.
package orchestratorhttp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Runtime is what the composition root binds once the transport Server exists.
// A missing broker fails closed with a store_unavailable refusal.
type Runtime struct {
	daemonports.OrchestratorHostPorts
	Broker             *orchestrator.Broker
	Store              *store.Store
	StateDir           string
	StartedAt          int64
	Runs               *app.Runs
	Reading            func(context.Context) session.Inventory
	FreshReading       func(context.Context) session.Inventory
	SessionSubroute    func(http.ResponseWriter, *http.Request, string, string)
	NameHandoff        func(orchestrator.Handoff)
	OpenMachineSession func(context.Context, session.Inventory, string, string) (app.Started, error)
	TreeBytes          daemonports.TreeBytesFunc
	Now                func() time.Time
}

// Service owns the coordination routes and their runtime dependencies.
type Service struct {
	mu      sync.Mutex
	rt      Runtime
	retired retiredWorkflow
}

// New constructs the orchestrator HTTP module with an optional initial runtime.
func New(rt Runtime) *Service {
	s := &Service{}
	s.BindRuntime(rt)
	return s
}

// BindRuntime swaps in the runtime supplied by the daemon.
func (s *Service) BindRuntime(rt Runtime) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rt.Broker == nil {
		rt.Broker = s.rt.Broker
	}
	if rt.Runs == nil && rt.Store != nil {
		rt.Runs = &app.Runs{Store: rt.Store}
	}
	s.rt = rt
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

func (s *Service) reading(ctx context.Context) session.Inventory {
	if read := s.snapshot().Reading; read != nil {
		return read(ctx)
	}
	return session.Inventory{}
}

func (s *Service) freshReading(ctx context.Context) session.Inventory {
	if read := s.snapshot().FreshReading; read != nil {
		return read(ctx)
	}
	return s.reading(ctx)
}

func (s *Service) now() time.Time {
	if now := s.snapshot().Now; now != nil {
		return now()
	}
	return time.Now()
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

func (s *Service) coordinatorAttached(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.snapshot().Store == nil {
			httptransport.WriteRawRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "orchestrator store is not attached")
			return
		}
		h(w, r)
	}
}

func (s *Service) sessionRoute(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(httptransport.RoutePath(r), "/v1/orchestrator/sessions/")
	terminal, action, _ := strings.Cut(rest, "/")
	id := httptransport.DecodeSegment(terminal)
	switch {
	case action == "run":
		s.sessionRun(w, r, id)
	case action == "workflow" && id != "":
		s.brokerSessionWorkflow(w, r)
	default:
		if next := s.snapshot().SessionSubroute; next != nil {
			next(w, r, id, action)
			return
		}
		httptransport.WriteNoSuchRoute(w, r)
	}
}

// Routes returns every moved coordination route with its gate policy.
func (s *Service) Routes() []httptransport.RouteSpec {
	route := func(pattern string, h http.HandlerFunc, policy httptransport.RoutePolicy) httptransport.RouteSpec {
		return httptransport.RouteSpec{Route: httptransport.Route{Method: "*", Pattern: pattern},
			Handle: h, Policy: policy}
	}
	broker := func(pattern string, h http.HandlerFunc) httptransport.RouteSpec {
		return route(pattern, s.attached(h), httptransport.PolicyOrchestrator)
	}
	return []httptransport.RouteSpec{
		route("/v1/orchestrator/tasks", s.attached(s.tasksRoute), httptransport.PolicyMachineHandler),
		route("/v1/orchestrator/tasks/", s.attached(s.orchestratorTaskRoute), httptransport.PolicyOrchestratorTasks),
		broker("/v1/orchestrator/inventory", s.brokerInventory),
		broker("/v1/orchestrator/inflight", s.brokerInflight),
		broker("/v1/orchestrator/messages", s.brokerMessages),
		broker("/v1/orchestrator/whoami", s.brokerWhoAmI),
		broker("/v1/orchestrator/sessions", s.brokerAddressBook),
		route("/v1/orchestrator/assistants", s.brokerAssistants, httptransport.PolicyOrchestrator),
		broker("/v1/orchestrator/landings", s.brokerLandings),
		broker("/v1/orchestrator/notify", s.brokerMachineNotify),
		broker("/v1/orchestrator/leases", s.leasesRoute),
		broker("/v1/orchestrator/leases/", s.leasesRoute),
		broker("/v1/orchestrator/waits", s.waitsRoute),
		broker("/v1/orchestrator/waits/", s.waitsRoute),
		broker("/v1/orchestrator/completions", s.completionsRoute),
		broker("/v1/orchestrator/completions/", s.completionsRoute),
		broker("/v1/orchestrator/detached-tasks", s.brokerDetached),
		broker("/v1/orchestrator/callbacks", s.brokerCallback),
		broker("/v1/orchestrator/handoffs", s.handoffsRoute),
		broker("/v1/orchestrator/handoffs/", s.handoffsRoute),
		broker("/v1/orchestrator/root-assignments", s.rootAssignmentsRoute),
		broker("/v1/orchestrator/root-assignments/", s.rootAssignmentsRoute),
		broker("/v1/orchestrator/graphs", s.graphsRoute),
		broker("/v1/orchestrator/reclaim", s.reclaimRoute),
		broker("/v1/orchestrator/resources", s.taskResourcesRoute),
		broker("/v1/orchestrator/resources/", s.taskResourcesRoute),
		route("/v1/orchestrator/coordinator", s.coordinatorAttached(s.orchestratorCoordinatorRoute), httptransport.PolicyOrchestrator),
		route("/v1/orchestrator/coordinator/", s.coordinatorAttached(s.orchestratorCoordinatorRoute), httptransport.PolicyOrchestrator),
		route("/v1/orchestrator/sessions/", s.sessionRoute, httptransport.PolicyOrchestrator),
		route("/v1/next/obligations", s.attached(s.obligations), httptransport.PolicyDeviceDefault),
		route("/v1/next/coordinator", s.coordinatorAttached(s.coordinatorRoute),
			httptransport.PolicyMachineOnly("Moving the machine coordinator needs the orchestrator token.")),
		route("/v1/board/tracks", s.boardTracks, httptransport.PolicyDeviceDefault),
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

// TransportHooks connects the remaining core Session and diagnostics callers.
func (s *Service) TransportHooks() daemonports.OrchestratorHooks {
	return daemonports.OrchestratorHooks{
		OwnCrown: OwnCrown, StartCoordinator: s.StartCoordinator, PrepareWorkflow: s.PrepareWorkflowForAudience,
		FillWorkflowInfo: s.FillWorkflowInfo, WorkflowRetired: s.WorkflowRetired, LowDiskSources: s.LowDiskSources,
		MatchRootWorkProcess: MatchRootWorkProcess, OwnChild: OwnChild,
		OwnOverlay: s.OwnOverlay, OwnOverlayOf: s.OwnOverlayOf, TaskPage: s.TaskPage,
		LifecycleEvidence: s.LifecycleEvidence, TaskProjectDirs: s.TaskProjectDirs,
		BrokerDiagnostics: s.Diagnostics, StartBroker: s.StartBroker, StartWorkGateCoordinator: s.StartWorkGateCoordinator,
	}
}

func (s *Service) quota(assistant string, now time.Time) limits.Quota {
	if read := s.snapshot().Quota; read != nil {
		return read(assistant, now)
	}
	return limits.Quota{}
}

func (s *Service) publishedSessions(ctx context.Context, inv session.Inventory) daemonports.PublishedSessions {
	if read := s.snapshot().PublishedSessions; read != nil {
		return read(ctx, inv)
	}
	return daemonports.PublishedSessions{}
}

// MatchRootWorkProcess checks an opening receipt against a live process.
func MatchRootWorkProcess(a orchestrator.RootAssignment, live ownrecords.Live) bool {
	return ownOpenedIdentity(a.Executor.TerminalID, a.Assistant, a.Executor.OpenedAt, a.BriefedAt,
		map[string]ownrecords.Live{live.TerminalID: live}) != nil
}
