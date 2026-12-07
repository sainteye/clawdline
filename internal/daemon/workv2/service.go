// Package workv2 serves the Board compatibility, to-do, participation and
// human intervention HTTP endpoints.
package workv2

import (
	"context"
	"net/http"
	"time"

	boardstore "github.com/sainteye/clawdline/internal/adapters/board"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Runtime supplies the daemon-owned dependencies for the work routes.
type Runtime = daemonports.WorkRuntime

// Service owns the extracted work handlers and their participation state.
type Service struct {
	workCore
	automaticClose
	settings      *boardstore.Settings
	participation *app.Participation
}

type workCore struct {
	runtime                      Runtime
	dir                          string
	system                       *app.WorkSystemV2
	serveHumanInterventions      func(http.ResponseWriter, *http.Request, []string)
	serveAgentHumanInterventions func(http.ResponseWriter, *http.Request, []string)
}

type automaticClose struct {
	ports     *Runtime
	workClose workAutoClose
}

var _ httptransport.RouteModule = (*Service)(nil)

// New constructs the work module for the daemon state directory.
func New(dir string) *Service {
	return &Service{workCore: workCore{dir: dir}, settings: boardstore.OpenSettings(dir)}
}

// BindRuntime attaches the live dependencies before requests are served.
func (s *Service) BindRuntime(rt Runtime) {
	s.runtime = rt
	s.automaticClose.ports = &s.workCore.runtime
	s.serveHumanInterventions = s.HumanInterventions
	s.serveAgentHumanInterventions = s.AgentHumanInterventions
	board := app.NewWorkBoard(rt.Store)
	board.OpenLimit = httptransport.CapacityLimit(capacity.WorkOpen)
	board.Also = s.SweepParticipation
	s.system = app.NewWorkSystemV2(rt.Store)
	s.system.GateSettings = s.readGateSettings
	s.workClose.reviewSettled = rt.Close.ReviewSettled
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
func (s *Service) TransportHooks() daemonports.WorkV2Hooks {
	return daemonports.WorkV2Hooks{
		BoardTitles:      s.BoardTitles,
		OwnBoardTitles:   s.OwnBoardTitles,
		SessionTodos:     s.SessionTodos,
		SessionTodosRead: s.SessionTodosRead,

		HeardFrom: s.HeardFrom,

		WorkSystem: s.WorkSystem,

		HasProject:                   func(ctx context.Context, value string) bool { _, ok := s.Projects(ctx).resolve(value, ""); return ok },
		TodoConversation:             s.sessionTodoConversation,
		RootReminderTail:             s.rootReminderTail,
		AddUnacknowledgedCompletions: s.addUnacknowledgedCompletions,
		RunAutoClose:                 s.RunWorkAutoClose,
		SettleAwaitedAssignments:     s.SettleAwaitedAssignments,
		WorkViewerChanged:            s.workClose.changed,
		ViewSession:                  s.workClose.view,
		ViewerReading:                s.workClose.viewerReading,
		RefreshWorkViewer:            s.refreshWorkViewer,
		WorkAutoCloseViewer:          s.WorkAutoCloseViewer,
		RootCloseReport:              s.RootCloseReport,
		ChildCloseProof:              s.ChildCloseProof,
		ProposalDiagnostics:          s.ProposalDiagnostics,
	}
}

// Routes returns the directly mounted work routes and their gate policies.
func (s *Service) Routes() []httptransport.RouteSpec {
	pair := func(pattern string, handler http.HandlerFunc, policy httptransport.RoutePolicy) httptransport.RouteSpec {
		return httptransport.RouteSpec{Route: httptransport.Route{Method: "*", Pattern: pattern}, Handle: handler, Policy: policy}
	}
	return []httptransport.RouteSpec{
		pair("/v1/work/", s.workRoute, httptransport.PolicyMachineBoard),
		pair("/v1/settings/work-gates", s.workGateSettingsRoute, httptransport.PolicyLocalOrSend("This device may read, and not change work gates.")),
		pair("/v1/settings/workflow", s.workflowSettingsRoute, httptransport.PolicyLocalOrSend("This device may read, and not change work gates.")),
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
	s := &Service{}
	specs := s.Routes()
	routes := make([]httptransport.Route, 0, len(specs))
	for _, spec := range specs {
		routes = append(routes, spec.Route)
	}
	return routes
}

func (s *workCore) settingsFile() *nextconfig.File { return daemonports.SettingsFile(s.dir) }

func (s *workCore) readGateSettings(context.Context) (app.WorkV2GateSettings, error) {
	values, err := s.settingsFile().Read()
	if err != nil {
		return app.WorkV2GateSettings{}, err
	}
	gates := values.WorkGates()
	return app.WorkV2GateSettings{Planning: gates.Planning, Verify: gates.Verify}, nil
}

// WorkSystem supplies the shared application services for Session actions.
func (s *workCore) WorkSystem() *app.WorkSystemV2 { return s.system }

func (s *workCore) workV2() *app.WorkSystemV2 { return s.system }

func (s *workCore) beginWorkV2Write(w http.ResponseWriter, r *http.Request, actor string, raw []byte) (store.ReceiptKey, bool) {
	return daemonports.BeginWorkV2Write(s.runtime.Store, w, r, actor, raw)
}

// FindTodoConversation resolves a Session's to-do owner through the read path.
func (s *workCore) FindTodoConversation(ctx context.Context, id string) (string, error) {
	return s.sessionTodoConversation(ctx, id, true)
}

func (s *automaticClose) refreshWorkViewer(ctx context.Context, row session.Session) {
	s.ports.Close.RefreshWorkAutoCloseViewer(ctx, row, workAutoCloseViewLeaseLimit)
}

// WorkAutoCloseViewer checks both external and local viewers before Session close.
func (s *automaticClose) WorkAutoCloseViewer(ctx context.Context, row session.Session) string {
	if code := s.ports.Close.ExternalViewerRefusal(ctx, row, workAutoCloseViewLeaseLimit); code != "" {
		return code
	}
	if s.workClose.viewed(row.ID, time.Now()) {
		return "console_viewer_present_or_unknown"
	}
	return ""
}
