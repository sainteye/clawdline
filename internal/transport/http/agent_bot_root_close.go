package http

import (
	"context"
	"errors"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
)

// closeBotRoot is the broker's CloseBotRoot: a Bot closing a Root it opened
// with message_work close. It is the ordinary agent close: the same audit,
// a safe Session only, rechecked inside the terminal's lane, never forced.
// The one Root-specific check is that the terminal still runs that Root, so
// the closure receipt is written to the right Root Assignment.
func (s *Server) closeBotRoot(ctx context.Context, a orchestrator.RootAssignment) error {
	if a.Executor == nil || a.Executor.TerminalID == "" {
		return &orchestrator.BotRootCloseRefusal{Code: "session_not_found"}
	}
	caller := "bot"
	if a.BotOwner != nil {
		caller = "bot:" + a.BotOwner.Fence.Key.BotID
	}
	terminal := a.Executor.TerminalID
	audit, refusal := s.agentAuditClose(ctx, caller, terminal)
	if refusal != nil {
		return &orchestrator.BotRootCloseRefusal{Code: refusal.code}
	}
	if audit.RootAssignment != a.ID {
		return &orchestrator.BotRootCloseRefusal{Code: "session_not_found"}
	}
	switch audit.State {
	case string(contract.CloseabilityStateSafe):
	case string(contract.CloseabilityStateBlocked):
		return &orchestrator.BotRootCloseRefusal{Code: "close_blocked"}
	default:
		return &orchestrator.BotRootCloseRefusal{Code: "closeability_unknown"}
	}
	ctx, more := context.WithTimeout(ctx, closeBudget)
	defer more()
	guarded := app.WithOperationCheck(ctx, func() error {
		next, refusal := s.agentAuditClose(ctx, caller, terminal)
		if refusal != nil && refusal.code == "session_not_found" {
			return app.Refusal{Code: refusal.code, Detail: refusal.message}
		}
		if refusal != nil || next.Version != audit.Version || next.RootAssignment != a.ID ||
			next.State != string(contract.CloseabilityStateSafe) {
			return app.Refusal{Code: "close_not_proven", Detail: "The Session changed since it was read. Read its closeability again before closing."}
		}
		return nil
	})
	closed, err := s.closeActionsAs(caller).CloseAudited(guarded, audit.Target)
	if err != nil {
		var r app.Refusal
		if errors.As(err, &r) && (r.Code == "close_not_proven" || r.Code == "session_not_found") {
			return &orchestrator.BotRootCloseRefusal{Code: r.Code}
		}
		return err
	}
	return s.recordAuditedRootClosure(ctx, audit, closed, "close")
}
