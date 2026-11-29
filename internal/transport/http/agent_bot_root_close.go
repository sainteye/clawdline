package http

import (
	"context"
	"errors"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
)

// closeBotRoot is the broker's CloseBotRoot: a Bot closing the Session of a
// Root it opened, asked through message_work close. The broker has verified
// the Bot's capability against the Root's bot_owner; this runs the same
// closeability audit every agent close runs and closes only a safe Session,
// rechecking inside the terminal's lane as a board Lead's close does. It
// never forces, and writes the Root Assignment's closure receipt.
func (s *Server) closeBotRoot(ctx context.Context, a orchestrator.RootAssignment) error {
	if a.Executor == nil || a.Executor.TerminalID == "" {
		return &orchestrator.BotRootCloseRefusal{Code: "session_not_found"}
	}
	terminal := a.Executor.TerminalID
	audit, refusal := s.auditCloseFor(ctx, "", a.ID, terminal)
	if refusal != nil {
		return &orchestrator.BotRootCloseRefusal{Code: refusal.code}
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
		next, refusal := s.auditCloseFor(ctx, "", a.ID, terminal)
		if refusal != nil || next.Authority != "bot_owner" || next.Version != audit.Version ||
			next.State != string(contract.CloseabilityStateSafe) {
			return app.Refusal{Code: "close_not_proven", Detail: "The Session changed since it was read. Read its closeability again before closing."}
		}
		return nil
	})
	actor := "bot"
	if a.BotOwner != nil {
		actor = "bot:" + a.BotOwner.Fence.Key.BotID
	}
	closed, err := s.closeActionsAs(actor).CloseAudited(guarded, audit.Target)
	if err != nil {
		var r app.Refusal
		if errors.As(err, &r) && r.Code == "close_not_proven" {
			return &orchestrator.BotRootCloseRefusal{Code: "close_not_proven"}
		}
		return err
	}
	return s.recordAuditedRootClosure(ctx, audit, closed, "close")
}
