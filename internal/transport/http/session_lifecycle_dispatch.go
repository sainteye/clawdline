package http

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func (s *Server) agentSessions(w http.ResponseWriter, r *http.Request, parts []string) {
	if s.lifecycle == nil {
		writeNoSuchRoute(w, r)
		return
	}
	s.lifecycle.AgentSessions(w, r, parts)
}

func (s *Server) refuseOrdinaryShell(w http.ResponseWriter, r *http.Request) bool {
	if s.lifecycle == nil {
		writeNoSuchRoute(w, r)
		return true
	}
	return s.lifecycle.RefuseOrdinaryShell(w, r)
}

func (s *Server) sessionCallbackOutput(w http.ResponseWriter, r *http.Request, sessionID, shellID string) {
	if s.lifecycle == nil {
		writeNoSuchRoute(w, r)
		return
	}
	s.lifecycle.SessionCallbackOutput(w, r, sessionID, shellID)
}

func (s *Server) brokerWorkCloseAmendment(w http.ResponseWriter, r *http.Request, id string) {
	if s.lifecycle == nil {
		writeNoSuchRoute(w, r)
		return
	}
	s.lifecycle.WorkCloseAmendment(w, r, id)
}

type agentCloseRefusal struct{ code string }

func (s *Server) agentAuditClose(ctx context.Context, caller, terminal string) (WorkCloseAudit, *agentCloseRefusal) {
	if s.lifecycle == nil {
		return WorkCloseAudit{}, &agentCloseRefusal{code: "closeability_unknown"}
	}
	audit, code := s.lifecycle.AuditClose(ctx, caller, terminal)
	if code != "" {
		return audit, &agentCloseRefusal{code: code}
	}
	return audit, nil
}

func (s *Server) closeBotRoot(ctx context.Context, a orchestrator.RootAssignment) error {
	if s.lifecycle == nil {
		return &orchestrator.BotRootCloseRefusal{Code: "closeability_unknown"}
	}
	return s.lifecycle.CloseBotRoot(ctx, a)
}

func (s *Server) cancelBotRoot(ctx context.Context, a orchestrator.RootAssignment, reason string) error {
	if s.lifecycle == nil {
		return &orchestrator.BotRootCloseRefusal{Code: "closeability_unknown"}
	}
	return s.lifecycle.CancelBotRoot(ctx, a, reason)
}

func (s *Server) closeBotChild(ctx context.Context, r orchestrator.Record) error {
	if s.lifecycle == nil {
		return &orchestrator.BotRootCloseRefusal{Code: "closeability_unknown"}
	}
	return s.lifecycle.CloseBotChild(ctx, r)
}

func (s *Server) runScheduledCloses(ctx context.Context, tick time.Duration) {
	if s.lifecycle != nil {
		s.lifecycle.RunScheduledCloses(ctx, tick)
	}
}

func (s *Server) recordCloseEvent(ctx context.Context, kind, terminal string, payload map[string]any) {
	if s.lifecycle != nil {
		s.lifecycle.RecordCloseEvent(ctx, kind, terminal, payload)
	}
}

func (s *Server) scheduledClosesReading() capacity.Reading {
	if s.lifecycle == nil {
		return capacity.Reading{Known: true, Note: "in memory; a restart drops them"}
	}
	return s.lifecycle.ScheduledClosesReading()
}

func (s *Server) stopHeavyCallbacks(ctx context.Context, row session.Session, actor string) {
	if s.lifecycle != nil {
		s.lifecycle.StopHeavyCallbacks(ctx, row, actor)
	}
}

func (s *Server) runningHeavyCallback(ctx context.Context) (string, *contract.SessionHeavyWork, map[string]heavySlotPlace) {
	if s.lifecycle == nil {
		return "", nil, nil
	}
	return s.lifecycle.RunningHeavyCallback(ctx)
}

func (s *Server) callbackShells(records []orchestrator.Record, bad []orchestrator.Unreadable, err error,
	places map[string]heavySlotPlace) (map[string][]contract.SessionShell, bool) {
	if s.lifecycle == nil {
		return nil, false
	}
	return s.lifecycle.CallbackShells(records, bad, err, places)
}

type launchHoldHooks struct {
	opened func(string)
	count  func() int
}

func (s *Server) launchHolds() launchHoldHooks {
	if s.lifecycle == nil {
		return launchHoldHooks{opened: func(string) {}, count: func() int { return 0 }}
	}
	return launchHoldHooks{opened: s.lifecycle.NoteLaunch, count: s.lifecycle.LaunchHoldCount}
}

func (s *Server) cloudExecutionMachine() string {
	if line, ok := cloudLines.Load(s.cfg.Dir); ok {
		return line.(CloudLine).Status().MachineID
	}
	return ""
}

func (s *Server) executionMachine() string {
	if s.lifecycle == nil {
		return s.cloudExecutionMachine()
	}
	return s.lifecycle.ExecutionMachine()
}

func (s *Server) executionMemoReading() (int, int64) {
	if s.lifecycle == nil {
		return 0, 0
	}
	return s.lifecycle.ExecutionMemoReading()
}

func (s *Server) observeExecutions(ctx context.Context, inv session.Inventory,
	items []session.Session, lives []ownrecords.Live) map[string]string {
	if s.lifecycle == nil {
		return nil
	}
	return s.lifecycle.ObserveExecutions(ctx, inv, items, lives)
}

func (s *Server) AdmitExecutionTarget(ctx context.Context, machine, id, expected string) error {
	if s.lifecycle == nil {
		return &ExecutionRefusal{Code: "execution_check_unavailable"}
	}
	return s.lifecycle.AdmitExecutionTarget(ctx, machine, id, expected)
}

func (s *Server) admitPinnedSessionRequest(w http.ResponseWriter, r *http.Request) bool {
	if s.lifecycle == nil {
		return s.admitPinnedTarget(w, r, "")
	}
	return s.lifecycle.AdmitPinnedSessionRequest(w, r)
}

func (s *Server) admitPinnedTarget(w http.ResponseWriter, r *http.Request, id string) bool {
	if s.lifecycle != nil {
		return s.lifecycle.AdmitPinnedTarget(w, r, id)
	}
	if r.Header.Get("X-Clawdline-Target-Machine") == "" && r.Header.Get("X-Clawdline-Execution-Generation") == "" {
		return true
	}
	writeRefusal(w, http.StatusServiceUnavailable, "execution_check_unavailable",
		"The selected Session execution could not be confirmed on this machine.")
	return false
}
