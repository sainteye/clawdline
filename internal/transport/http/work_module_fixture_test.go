package http

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	workwire "github.com/sainteye/clawdline/internal/transport/http/workv2"
)

var configureTestWorkModule func(*Server, string, WorkRuntime) (RouteModule, TestWorkCallbacks)

var testRoutePolicies = sync.OnceValue(func() *routePolicyTable {
	s := &Server{}
	bindTestWorkModule(s)
	mountOrchestratorTest(s)
	s.sessionFixture()
	return buildRoutePolicyTable(s.routeTable())
})

// RegisterTestWorkModule connects the transport integration fixtures to the
// daemon's work module without introducing a production package cycle.
func RegisterTestWorkModule(configure func(*Server, string, WorkRuntime) (RouteModule, TestWorkCallbacks)) {
	configureTestWorkModule = configure
}

func bindTestWorkModule(s *Server) {
	state := workTestState(s)
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.module != nil && state.dir == s.cfg.Dir && state.broker == s.broker {
		return
	}
	rt := s.WorkRuntime()
	priorReview := rt.Close.ReviewSettled
	rt.Close.ReviewSettled = func(ctx context.Context, link pa.WorkLink, requested bool) bool {
		if fn := state.reviewSettled; fn != nil {
			return fn(ctx, link, requested)
		}
		return priorReview(ctx, link, requested)
	}
	rt.ReplaceMachineItemReceipt = func(ctx context.Context, k store.ReceiptKey, answer store.ReceiptAnswer) error {
		if fn := state.replaceMachineItemReceipt; fn != nil {
			return fn(ctx, k, answer)
		}
		return s.store.ReplaceReceipt(ctx, k, answer)
	}
	module, callbacks := configureTestWorkModule(s, s.cfg.Dir, rt)
	if state.module != nil {
		for i, mounted := range s.ext.modules {
			if mounted == state.module {
				s.ext.modules[i] = module
				break
			}
		}
	} else {
		WithRouteModule(module)(s)
	}
	state.module, state.callbacks = module, callbacks
	state.dir, state.broker = s.cfg.Dir, s.broker
}

func (s *Server) testWorkRoute(w http.ResponseWriter, r *http.Request) {
	bindTestWorkModule(s)
	path := routePath(r)
	var match RouteSpec
	for _, spec := range workTestState(s).module.Routes() {
		if (path == spec.Pattern || strings.HasSuffix(spec.Pattern, "/") && strings.HasPrefix(path, spec.Pattern)) &&
			len(spec.Pattern) > len(match.Pattern) {
			match = spec
		}
	}
	if match.Handle != nil {
		match.Handle(w, r)
		return
	}
	writeNoSuchRoute(w, r)
}

type TestWorkCallbacks struct {
	Assign              func(context.Context, string, string, int64, string, string, string, string, app.WorkV2Filer) (app.WorkV2View, error)
	Remind              func(context.Context, string, int64) (app.WorkV2View, error)
	SweepAutoClose      func(context.Context, time.Time, bool)
	SweepChildReminders func(context.Context, []session.Session, time.Time)
	SweepRootReminders  func(context.Context, []session.Session, time.Time)
	ItemWire            func(map[string]workwire.ProjectWire, app.WorkV2View) workwire.ItemWire
	ItemProjector       func(context.Context) func(app.WorkV2View) workwire.ItemWire
}

type testWorkState struct {
	mu                        sync.Mutex
	dir                       string
	broker                    *orchestrator.Broker
	module                    RouteModule
	callbacks                 TestWorkCallbacks
	reviewSettled             func(context.Context, pa.WorkLink, bool) bool
	replaceMachineItemReceipt func(context.Context, store.ReceiptKey, store.ReceiptAnswer) error
}

var testWorkStates sync.Map

func workTestState(s *Server) *testWorkState {
	if state, ok := testWorkStates.Load(s); ok {
		return state.(*testWorkState)
	}
	state, _ := testWorkStates.LoadOrStore(s, &testWorkState{})
	return state.(*testWorkState)
}

func resetTestWorkModule(s *Server) {
	state := workTestState(s)
	state.dir = ""
	bindTestWorkModule(s)
}

func (s *Server) workV2Route(w http.ResponseWriter, r *http.Request) {
	s.testWorkRoute(w, r)
}

func (s *Server) workflowSettingsRoute(w http.ResponseWriter, r *http.Request) {
	s.testWorkRoute(w, r)
}

func (s *Server) workGateSettingsRoute(w http.ResponseWriter, r *http.Request) {
	s.testWorkRoute(w, r)
}

func (s *Server) work() *app.WorkBoard {
	bindTestWorkModule(s)
	return app.NewWorkBoard(s.store)
}

func (s *Server) assignWorkV2(ctx context.Context, id, actor string, version int64,
	mode, terminal, assistant, model string, file app.WorkV2Filer) (app.WorkV2View, error) {
	bindTestWorkModule(s)
	return workTestState(s).callbacks.Assign(ctx, id, actor, version, mode, terminal, assistant, model, file)
}

func (s *Server) remindWorkV2(ctx context.Context, id string, version int64) (app.WorkV2View, error) {
	bindTestWorkModule(s)
	return workTestState(s).callbacks.Remind(ctx, id, version)
}

func (s *Server) workAutoClosePass(ctx context.Context, now time.Time, fallback bool) {
	bindTestWorkModule(s)
	workTestState(s).callbacks.SweepAutoClose(ctx, now, fallback)
}

func (s *Server) rootReminderPass(ctx context.Context, rows []session.Session, at time.Time) {
	bindTestWorkModule(s)
	workTestState(s).callbacks.SweepRootReminders(ctx, rows, at)
}

func (s *Server) childReminderPass(ctx context.Context, rows []session.Session, at time.Time) {
	bindTestWorkModule(s)
	workTestState(s).callbacks.SweepChildReminders(ctx, rows, at)
}

func (s *Server) workV2ItemOf(catalog map[string]workwire.ProjectWire, view app.WorkV2View) workwire.ItemWire {
	bindTestWorkModule(s)
	return workTestState(s).callbacks.ItemWire(catalog, view)
}

func (s *Server) workV2ItemProjector(ctx context.Context) func(app.WorkV2View) workwire.ItemWire {
	bindTestWorkModule(s)
	return workTestState(s).callbacks.ItemProjector(ctx)
}

type (
	workV2ProjectWire    = workwire.ProjectWire
	workV2ItemWire       = workwire.ItemWire
	workV2EventWire      = workwire.EventWire
	workV2StepWire       = workwire.StepWire
	workV2ProjectCatalog = map[string]workwire.ProjectWire
)

// The automatic passes are tested with the integrated terminal and broker.
const (
	workAutoCloseIdleLimit   = 2 * time.Minute
	workAutoCloseSweepLimit  = time.Minute
	rootUnreportedStuckLimit = 15 * time.Minute
	rootUnreportedTailLimit  = 1024
	workerEarlyIdleLimit     = 5 * time.Minute
)

type directTodoV2Wire = workwire.DirectTodoWire
