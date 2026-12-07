package sessionlifecycle

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type Service struct {
	runtime    daemonports.SessionLifecycleRuntime
	closes     closeSchedule
	executions executionMemo
	launches   launchHolds
}

func New() *Service {
	return &Service{launches: launchHolds{until: map[string]time.Time{}, now: time.Now}}
}

// BindRuntime connects existing Session, broker and work ports before serving.
func (s *Service) BindRuntime(runtime daemonports.SessionLifecycleRuntime) {
	s.runtime = runtime
}

var _ httptransport.RouteModule = (*Service)(nil)
var _ daemonports.SessionLifecycleService = (*Service)(nil)

// Routes adds no mux patterns. The Session, Work and Orchestrator modules
// delegate these subroutes after applying their existing shared-prefix gate.
func (s *Service) Routes() []httptransport.RouteSpec { return nil }

func (s *Service) HandleSessionRoute(w http.ResponseWriter, r *http.Request) bool {
	sessionID, agentID, ok := agentPath(r)
	if ok {
		s.sessionAgentRoute(w, r, sessionID, agentID)
	}
	return ok
}

func (s *Service) AuditClose(ctx context.Context, caller, terminal string) (daemonports.WorkCloseAudit, string) {
	audit, refusal := s.agentAuditClose(ctx, caller, terminal)
	if refusal != nil {
		return audit, refusal.code
	}
	return audit, ""
}

func (s *Service) NoteLaunch(id string) { s.launches.opened(id) }

func (s *Service) LaunchHoldCount() int { return s.launches.count() }

func (s *Service) ExecutionMemoReading() (int, int64) { return s.executions.reading() }
