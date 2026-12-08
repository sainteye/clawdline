package daemon

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func agentSessions(s *Server, w http.ResponseWriter, r *http.Request, parts []string) {
	if s.lifecycle == nil {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	s.lifecycle.AgentSessions(w, r, parts)
}

func refuseOrdinaryShell(s *Server, w http.ResponseWriter, r *http.Request) bool {
	if s.lifecycle == nil {
		httptransport.WriteNoSuchRoute(w, r)
		return true
	}
	return s.lifecycle.RefuseOrdinaryShell(w, r)
}

func sessionCallbackOutput(s *Server, w http.ResponseWriter, r *http.Request, sessionID, shellID string) {
	if s.lifecycle == nil {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	s.lifecycle.SessionCallbackOutput(w, r, sessionID, shellID)
}

func brokerWorkCloseAmendment(s *Server, w http.ResponseWriter, r *http.Request, id string) {
	if s.lifecycle == nil {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	s.lifecycle.WorkCloseAmendment(w, r, id)
}

type agentCloseRefusal struct{ code string }

func agentAuditClose(s *Server, ctx context.Context, caller, terminal string) (daemonports.WorkCloseAudit, *agentCloseRefusal) {
	if s.lifecycle == nil {
		return daemonports.WorkCloseAudit{}, &agentCloseRefusal{code: "closeability_unknown"}
	}
	audit, code := s.lifecycle.AuditClose(ctx, caller, terminal)
	if code != "" {
		return audit, &agentCloseRefusal{code: code}
	}
	return audit, nil
}

func closeBotRoot(s *Server, ctx context.Context, a model.RootAssignment) error {
	if s.lifecycle == nil {
		return &botsvc.BotRootCloseRefusal{Code: "closeability_unknown"}
	}
	return s.lifecycle.CloseBotRoot(ctx, a)
}

func cancelBotRoot(s *Server, ctx context.Context, a model.RootAssignment, reason string) error {
	if s.lifecycle == nil {
		return &botsvc.BotRootCloseRefusal{Code: "closeability_unknown"}
	}
	return s.lifecycle.CancelBotRoot(ctx, a, reason)
}

func closeBotChild(s *Server, ctx context.Context, r brokerstate.Record) error {
	if s.lifecycle == nil {
		return &botsvc.BotRootCloseRefusal{Code: "closeability_unknown"}
	}
	return s.lifecycle.CloseBotChild(ctx, r)
}

func runScheduledCloses(s *Server, ctx context.Context, tick time.Duration) {
	if s.lifecycle != nil {
		s.lifecycle.RunScheduledCloses(ctx, tick)
	}
}

func recordCloseEvent(s *Server, ctx context.Context, kind, terminal string, payload map[string]any) {
	if s.lifecycle != nil {
		s.lifecycle.RecordCloseEvent(ctx, kind, terminal, payload)
	}
}

func scheduledClosesReading(s *Server) capacity.Reading {
	if s.lifecycle == nil {
		return capacity.Reading{Known: true, Note: "in memory; a restart drops them"}
	}
	return s.lifecycle.ScheduledClosesReading()
}

func stopHeavyCallbacks(s *Server, ctx context.Context, row session.Session, actor string) {
	if s.lifecycle != nil {
		s.lifecycle.StopHeavyCallbacks(ctx, row, actor)
	}
}

func runningHeavyCallback(s *Server, ctx context.Context) (string, *contract.SessionHeavyWork, map[string]daemonports.HeavySlotPlace) {
	if s.lifecycle == nil {
		return "", nil, nil
	}
	return s.lifecycle.RunningHeavyCallback(ctx)
}

func callbackShells(s *Server, records []brokerstate.Record, bad []outboxsvc.Unreadable, err error,
	places map[string]daemonports.HeavySlotPlace) (map[string][]contract.SessionShell, bool) {
	if s.lifecycle == nil {
		return nil, false
	}
	return s.lifecycle.CallbackShells(records, bad, err, places)
}

func cloudExecutionMachine(s *Server) string {
	if line, ok := httptransport.RegisteredCloudLine(s.cfg.Dir); ok {
		return line.(httptransport.CloudLine).Status().MachineID
	}
	return ""
}

func executionMachine(s *Server) string {
	if s.lifecycle == nil {
		return cloudExecutionMachine(s)
	}
	return s.lifecycle.ExecutionMachine()
}

func executionMemoReading(s *Server) (int, int64) {
	if s.lifecycle == nil {
		return 0, 0
	}
	return s.lifecycle.ExecutionMemoReading()
}

func observeExecutions(s *Server, ctx context.Context, inv session.Inventory,
	items []session.Session, lives []ownrecords.Live) map[string]string {
	if s.lifecycle == nil {
		return nil
	}
	return s.lifecycle.ObserveExecutions(ctx, inv, items, lives)
}

func (s *Server) AdmitExecutionTarget(ctx context.Context, machine, id, expected string) error {
	if s.lifecycle == nil {
		return &daemonports.ExecutionRefusal{Code: "execution_check_unavailable"}
	}
	return s.lifecycle.AdmitExecutionTarget(ctx, machine, id, expected)
}

func admitPinnedSessionRequest(s *Server, w http.ResponseWriter, r *http.Request) bool {
	if s.lifecycle == nil {
		return admitPinnedTarget(s, w, r, "")
	}
	return s.lifecycle.AdmitPinnedSessionRequest(w, r)
}

func admitPinnedTarget(s *Server, w http.ResponseWriter, r *http.Request, id string) bool {
	if s.lifecycle != nil {
		return s.lifecycle.AdmitPinnedTarget(w, r, id)
	}
	if r.Header.Get("X-Clawdline-Target-Machine") == "" && r.Header.Get("X-Clawdline-Execution-Generation") == "" {
		return true
	}
	httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "execution_check_unavailable",
		"The selected Session execution could not be confirmed on this machine.")
	return false
}
