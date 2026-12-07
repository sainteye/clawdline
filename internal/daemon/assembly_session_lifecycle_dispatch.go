package daemon

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (part *sessionAssembly) agentSessions(w http.ResponseWriter, r *http.Request, parts []string) {
	s := part.server
	if s.lifecycle == nil {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	s.lifecycle.AgentSessions(w, r, parts)
}

func (part *sessionAssembly) refuseOrdinaryShell(w http.ResponseWriter, r *http.Request) bool {
	s := part.server
	if s.lifecycle == nil {
		httptransport.WriteNoSuchRoute(w, r)
		return true
	}
	return s.lifecycle.RefuseOrdinaryShell(w, r)
}

func (part *sessionAssembly) sessionCallbackOutput(w http.ResponseWriter, r *http.Request, sessionID, shellID string) {
	s := part.server
	if s.lifecycle == nil {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	s.lifecycle.SessionCallbackOutput(w, r, sessionID, shellID)
}

func (part *sessionAssembly) brokerWorkCloseAmendment(w http.ResponseWriter, r *http.Request, id string) {
	s := part.server
	if s.lifecycle == nil {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	s.lifecycle.WorkCloseAmendment(w, r, id)
}

type agentCloseRefusal struct{ code string }

func (part *sessionAssembly) agentAuditClose(ctx context.Context, caller, terminal string) (daemonports.WorkCloseAudit, *agentCloseRefusal) {
	s := part.server
	if s.lifecycle == nil {
		return daemonports.WorkCloseAudit{}, &agentCloseRefusal{code: "closeability_unknown"}
	}
	audit, code := s.lifecycle.AuditClose(ctx, caller, terminal)
	if code != "" {
		return audit, &agentCloseRefusal{code: code}
	}
	return audit, nil
}

func (part *sessionAssembly) closeBotRoot(ctx context.Context, a orchestrator.RootAssignment) error {
	s := part.server
	if s.lifecycle == nil {
		return &orchestrator.BotRootCloseRefusal{Code: "closeability_unknown"}
	}
	return s.lifecycle.CloseBotRoot(ctx, a)
}

func (part *sessionAssembly) cancelBotRoot(ctx context.Context, a orchestrator.RootAssignment, reason string) error {
	s := part.server
	if s.lifecycle == nil {
		return &orchestrator.BotRootCloseRefusal{Code: "closeability_unknown"}
	}
	return s.lifecycle.CancelBotRoot(ctx, a, reason)
}

func (part *sessionAssembly) closeBotChild(ctx context.Context, r orchestrator.Record) error {
	s := part.server
	if s.lifecycle == nil {
		return &orchestrator.BotRootCloseRefusal{Code: "closeability_unknown"}
	}
	return s.lifecycle.CloseBotChild(ctx, r)
}

func (part *sessionAssembly) runScheduledCloses(ctx context.Context, tick time.Duration) {
	s := part.server
	if s.lifecycle != nil {
		s.lifecycle.RunScheduledCloses(ctx, tick)
	}
}

func (part *sessionAssembly) recordCloseEvent(ctx context.Context, kind, terminal string, payload map[string]any) {
	s := part.server
	if s.lifecycle != nil {
		s.lifecycle.RecordCloseEvent(ctx, kind, terminal, payload)
	}
}

func (part *sessionAssembly) scheduledClosesReading() capacity.Reading {
	s := part.server
	if s.lifecycle == nil {
		return capacity.Reading{Known: true, Note: "in memory; a restart drops them"}
	}
	return s.lifecycle.ScheduledClosesReading()
}

func (part *sessionAssembly) stopHeavyCallbacks(ctx context.Context, row session.Session, actor string) {
	s := part.server
	if s.lifecycle != nil {
		s.lifecycle.StopHeavyCallbacks(ctx, row, actor)
	}
}

func (part *sessionAssembly) runningHeavyCallback(ctx context.Context) (string, *contract.SessionHeavyWork, map[string]daemonports.HeavySlotPlace) {
	s := part.server
	if s.lifecycle == nil {
		return "", nil, nil
	}
	return s.lifecycle.RunningHeavyCallback(ctx)
}

func (part *sessionAssembly) callbackShells(records []orchestrator.Record, bad []orchestrator.Unreadable, err error,
	places map[string]daemonports.HeavySlotPlace) (map[string][]contract.SessionShell, bool) {
	s := part.server
	if s.lifecycle == nil {
		return nil, false
	}
	return s.lifecycle.CallbackShells(records, bad, err, places)
}

type launchHoldHooks struct {
	opened func(string)
	count  func() int
}

func (part *sessionAssembly) launchHolds() launchHoldHooks {
	s := part.server
	if s.lifecycle == nil {
		return launchHoldHooks{opened: func(string) {}, count: func() int { return 0 }}
	}
	return launchHoldHooks{opened: s.lifecycle.NoteLaunch, count: s.lifecycle.LaunchHoldCount}
}

func (part *sessionAssembly) cloudExecutionMachine() string {
	s := part.server
	if line, ok := httptransport.RegisteredCloudLine(s.cfg.Dir); ok {
		return line.(httptransport.CloudLine).Status().MachineID
	}
	return ""
}

func (part *sessionAssembly) executionMachine() string {
	s := part.server
	if s.lifecycle == nil {
		return s.cloudExecutionMachine()
	}
	return s.lifecycle.ExecutionMachine()
}

func (part *sessionAssembly) executionMemoReading() (int, int64) {
	s := part.server
	if s.lifecycle == nil {
		return 0, 0
	}
	return s.lifecycle.ExecutionMemoReading()
}

func (part *sessionAssembly) observeExecutions(ctx context.Context, inv session.Inventory,
	items []session.Session, lives []ownrecords.Live) map[string]string {
	s := part.server
	if s.lifecycle == nil {
		return nil
	}
	return s.lifecycle.ObserveExecutions(ctx, inv, items, lives)
}

func (part *sessionAssembly) AdmitExecutionTarget(ctx context.Context, machine, id, expected string) error {
	s := part.server
	if s.lifecycle == nil {
		return &daemonports.ExecutionRefusal{Code: "execution_check_unavailable"}
	}
	return s.lifecycle.AdmitExecutionTarget(ctx, machine, id, expected)
}

func (part *sessionAssembly) admitPinnedSessionRequest(w http.ResponseWriter, r *http.Request) bool {
	s := part.server
	if s.lifecycle == nil {
		return s.admitPinnedTarget(w, r, "")
	}
	return s.lifecycle.AdmitPinnedSessionRequest(w, r)
}

func (part *sessionAssembly) admitPinnedTarget(w http.ResponseWriter, r *http.Request, id string) bool {
	s := part.server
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
