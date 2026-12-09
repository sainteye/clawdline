package daemon

import (
	"context"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type sessionLifecycleAssembly struct {
	host         daemonHost
	ext          *featureBindings
	sessions     *sessionAssembly
	work         *workAssembly
	orchestrator *orchestratorAssembly
	projects     *projectsAssembly
	configCloud  *configCloudAssembly
	integrations *integrationsAssembly
}

type agentCloseRefusal struct{ code string }

func (a *sessionLifecycleAssembly) agentAuditClose(ctx context.Context, caller, terminal string) (daemonports.WorkCloseAudit, *agentCloseRefusal) {
	lc := a.host.lifecycleSvc()
	if lc == nil {
		return daemonports.WorkCloseAudit{}, &agentCloseRefusal{code: "closeability_unknown"}
	}
	audit, code := lc.AuditClose(ctx, caller, terminal)
	if code != "" {
		return audit, &agentCloseRefusal{code: code}
	}
	return audit, nil
}

func (a *sessionLifecycleAssembly) closeBotRoot(ctx context.Context, assignment model.RootAssignment) error {
	if lc := a.host.lifecycleSvc(); lc != nil {
		return lc.CloseBotRoot(ctx, assignment)
	}
	return &botsvc.BotRootCloseRefusal{Code: "closeability_unknown"}
}

func (a *sessionLifecycleAssembly) cancelBotRoot(ctx context.Context, assignment model.RootAssignment, reason string) error {
	if lc := a.host.lifecycleSvc(); lc != nil {
		return lc.CancelBotRoot(ctx, assignment, reason)
	}
	return &botsvc.BotRootCloseRefusal{Code: "closeability_unknown"}
}

func (a *sessionLifecycleAssembly) closeBotChild(ctx context.Context, r brokerstate.Record) error {
	if lc := a.host.lifecycleSvc(); lc != nil {
		return lc.CloseBotChild(ctx, r)
	}
	return &botsvc.BotRootCloseRefusal{Code: "closeability_unknown"}
}

func (a *sessionLifecycleAssembly) cloudExecutionMachine() string {
	if line, ok := httptransport.RegisteredCloudLine(a.host.config().Dir); ok {
		return line.(httptransport.CloudLine).Status().MachineID
	}
	return ""
}

func (a *sessionLifecycleAssembly) executionMachine() string {
	if lc := a.host.lifecycleSvc(); lc != nil {
		return lc.ExecutionMachine()
	}
	return a.cloudExecutionMachine()
}

func (a *sessionLifecycleAssembly) executionMemoReading() (int, int64) {
	if lc := a.host.lifecycleSvc(); lc != nil {
		return lc.ExecutionMemoReading()
	}
	return 0, 0
}

func (a *sessionLifecycleAssembly) observeExecutions(ctx context.Context, inv session.Inventory,
	items []session.Session, lives []ownrecords.Live) map[string]string {
	if lc := a.host.lifecycleSvc(); lc != nil {
		return lc.ObserveExecutions(ctx, inv, items, lives)
	}
	return nil
}

func (s *Server) AdmitExecutionTarget(ctx context.Context, machine, id, expected string) error {
	if s.lifecycle == nil {
		return &daemonports.ExecutionRefusal{Code: "execution_check_unavailable"}
	}
	return s.lifecycle.AdmitExecutionTarget(ctx, machine, id, expected)
}

func (a *sessionLifecycleAssembly) admitPinnedSessionRequest(w http.ResponseWriter, r *http.Request) bool {
	if lc := a.host.lifecycleSvc(); lc != nil {
		return lc.AdmitPinnedSessionRequest(w, r)
	}
	return a.admitPinnedTarget(w, r, "")
}

func (a *sessionLifecycleAssembly) admitPinnedTarget(w http.ResponseWriter, r *http.Request, id string) bool {
	if lc := a.host.lifecycleSvc(); lc != nil {
		return lc.AdmitPinnedTarget(w, r, id)
	}
	if r.Header.Get("X-Clawdline-Target-Machine") == "" && r.Header.Get("X-Clawdline-Execution-Generation") == "" {
		return true
	}
	httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "execution_check_unavailable",
		"The selected Session execution could not be confirmed on this machine.")
	return false
}
