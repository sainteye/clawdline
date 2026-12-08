package dispatchsvc

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	orchmodel "github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type rootLaunchEffortKey struct{}

func withRootLaunchEffort(ctx context.Context, effort string) context.Context {
	if effort == "" {
		return ctx
	}
	return context.WithValue(ctx, rootLaunchEffortKey{}, effort)
}

func rootLaunchEffort(ctx context.Context) string {
	v, _ := ctx.Value(rootLaunchEffortKey{}).(string)
	return v
}

// briefIfLive checks whether the task was already cancelled while its terminal
// was opening; if so, it closes the newly opened terminal without briefing.
func (b *Coordination) briefIfLive(ctx context.Context, r brokerstate.Record) error {
	if cur, _, err := b.tasks.Record(ctx, r.ID); err == nil && cur.State.Terminal() {
		b.closeJustOpenedChild(ctx, r)
		return unbriefed{errors.New("task already terminal during launch")}
	}
	return b.dispatch.brief(ctx, r)
}

func (b *Coordination) FinishRootAssignment(ctx context.Context, a orchmodel.RootAssignment, req brokerstate.RootAssignmentRequest, dir string) orchmodel.RootAssignment {
	id := a.ID
	if cur, err := b.RootAssignmentByID(ctx, id); err == nil && (cur.State == orchmodel.AssignmentFailed || cur.Closure != nil) {
		return cur
	}
	model := a.Model
	if model == "default" {
		model = ""
	}
	launchCtx := withRootLaunchEffort(ctx, a.ReasoningEffort)
	opened, err := b.OpenSession(launchCtx, a.ProjectDir, SessionName("root", id), a.Assistant, model, req.Persona, []string{dir})
	if err != nil {
		out, _ := b.recordAssignmentOutcome(ctx, id, "root_assignment.failed", func(x *orchmodel.RootAssignment) {
			if x.State == orchmodel.AssignmentFailed || x.Closure != nil {
				return
			}
			x.State, x.Failure = orchmodel.AssignmentFailed, "terminal_open_failed: "+err.Error()
		})
		return out
	}
	cancelledDuringLaunch := false
	a, _ = b.recordAssignmentOutcome(ctx, id, "root_assignment.terminal_opened", func(x *orchmodel.RootAssignment) {
		if x.State == orchmodel.AssignmentFailed || x.Closure != nil {
			cancelledDuringLaunch = true
			return
		}
		x.State, x.Executor = orchmodel.AssignmentTerminalOpened, &opened
	})
	if cancelledDuringLaunch {
		b.CloseCancelledRootSession(ctx, a, opened)
		return a
	}
	if err := b.WaitComposerOrDialog(ctx, opened.TerminalID, a.Assistant, ComposerWait); err != nil {
		if errors.Is(err, ErrShowingDialog) {
			a, _ = b.recordAssignmentOutcome(ctx, id, "root_assignment.awaiting_dialog", func(x *orchmodel.RootAssignment) {
				if x.State == orchmodel.AssignmentFailed || x.Closure != nil {
					return
				}
				x.State, x.AwaitingDialogSince = orchmodel.AssignmentAwaitingDialog, b.tasks.Now().Unix()
			})
			return a
		}
		if cur, rerr := b.RootAssignmentByID(ctx, id); rerr == nil && (cur.State == orchmodel.AssignmentFailed || cur.Closure != nil) {
			return cur
		}
		return b.failAssignment(ctx, id, "brief_failed: "+err.Error())
	}
	if cur, rerr := b.RootAssignmentByID(ctx, id); rerr == nil && (cur.State == orchmodel.AssignmentFailed || cur.Closure != nil) {
		b.CloseCancelledRootSession(ctx, cur, opened)
		return cur
	}
	if briefed, err := b.briefAssignment(ctx, a); err != nil {
		if cur, rerr := b.RootAssignmentByID(ctx, id); rerr == nil && (cur.State == orchmodel.AssignmentFailed || cur.Closure != nil) {
			return cur
		}
		a = b.failAssignment(ctx, id, "brief_failed: "+err.Error())
	} else {
		a = briefed
	}
	return a
}

// CloseCancelledRootSession closes a Session that finishRootAssignment opened
// after cancellation had already won the durable assignment state.
func (b *Coordination) CloseCancelledRootSession(ctx context.Context, a orchmodel.RootAssignment, opened orchmodel.OpenedSession) {
	if opened.TerminalID == "" {
		return
	}
	target := a
	target.Executor = &opened
	if cancelBotRoot := b.runtime.CancelBotRootFn(); cancelBotRoot != nil {
		_ = cancelBotRoot(ctx, target, "cancelled during launch")
		return
	}
	if opened.Backend == "tmux" && b.host.Launcher != nil {
		_, _ = b.host.Launcher.CloseTmuxSession(ctx, opened.TerminalID, SessionName("root", a.ID))
	}
}

// closeJustOpenedChild closes a terminal tab opened by spawn after the task
// was already settled (e.g. cancelled mid-launch).
func (b *Coordination) closeJustOpenedChild(ctx context.Context, r brokerstate.Record) {
	if b.host.Launcher == nil || r.ChildTerminalID == "" {
		return
	}
	switch r.ChildBackend {
	case "tmux":
		_, _ = b.host.Launcher.CloseTmuxSession(ctx, r.ChildTerminalID, brokerstate.ChildSessionName(r.ID))
	case "iterm":
		if closer, ok := b.host.Launcher.(brokerstate.ItermCloser); ok {
			_, _ = closer.CloseITermChild(ctx, r.ChildTerminalID, b.tasks.Now())
		}
	}
}

// StopChildBeforeCancel attempts to stop a live worker before settlement
// releases its claims. On error, the caller must keep the task live and claims
// intact rather than reporting an unconfirmed cancellation.
func (b *Coordination) StopChildBeforeCancel(ctx context.Context, r brokerstate.Record) (stopped bool, err error) {
	if r.ChildTerminalID == "" || r.Callback != nil {
		return false, nil
	}
	switch r.ChildBackend {
	case "owned":
		if r.ChildConversationID == "" {
			// Still binding native conversation; owned_child.go checks
			// held.State.Terminal() and closes it as soon as OpenOwnedChild returns.
			return false, nil
		}
		if !b.host.CanCloseOwnedChild() {
			return false, errors.New("owned_child_close_unavailable")
		}
		if err := b.host.OwnedChildren.CloseChild(ctx, r.ChildTerminalID, r.ChildConversationID, brokerstate.ChildCWD(r)); err != nil {
			return false, err
		}
		return true, nil
	case "tmux":
		if b.host.Launcher == nil {
			return false, errors.New("launcher_unavailable")
		}
		if _, err := b.host.Launcher.CloseTmuxSession(ctx, r.ChildTerminalID, brokerstate.ChildSessionName(r.ID)); err != nil {
			return false, err
		}
		return true, nil
	case "iterm":
		closer, ok := b.host.Launcher.(brokerstate.ItermCloser)
		if !ok {
			return false, errors.New("iterm_close_unavailable")
		}
		if _, err := closer.CloseITermChild(ctx, r.ChildTerminalID, b.tasks.Now()); err != nil {
			return false, err
		}
		return true, nil
	default:
		return false, nil
	}
}

// CancelRootAssignment is the shared Root cancellation path used by both MCP
// message_work(cancel=true) and CLI `clawdline task cancel`.
func (b *Coordination) CancelRootAssignment(ctx context.Context, a orchmodel.RootAssignment, reason string) (updated orchmodel.RootAssignment, replayed bool, err error) {
	if a.State == orchmodel.AssignmentFailed && a.Closure != nil && a.Closure.Method == "cancelled" {
		return a, true, nil
	}
	if a.Closure != nil || a.State == orchmodel.AssignmentFailed || (a.BotOwner != nil && a.BotOwner.DeliveredAt > 0) {
		return orchmodel.RootAssignment{}, false, brokerstate.AssistantFailure(pa.Expired, "work_finished")
	}
	if a.Executor == nil || a.Executor.TerminalID == "" {
		res, recErr := b.recordAssignmentOutcome(ctx, a.ID, "root_assignment.cancelled", func(x *orchmodel.RootAssignment) {
			if x.Closure != nil || x.State == orchmodel.AssignmentFailed {
				return
			}
			x.State = orchmodel.AssignmentFailed
			x.Failure = "cancelled: " + reason
			x.Closure = &orchmodel.RootAssignmentClosure{Method: "cancelled", Forced: true, Safe: false, ClosedAt: b.tasks.Now().Unix()}
		})
		if recErr != nil {
			return orchmodel.RootAssignment{}, false, brokerstate.AssistantFailure(pa.OutcomeUnknown, "root_cancel")
		}
		if res.Executor != nil && res.Executor.TerminalID != "" && res.Closure == nil {
			// Launcher bound Executor concurrently; fall through to stop it.
			a = res
		} else {
			return res, false, nil
		}
	}
	cancelBotRoot := b.runtime.CancelBotRootFn()
	if cancelBotRoot == nil {
		return orchmodel.RootAssignment{}, false, brokerstate.AssistantFailure(pa.Unsupported, "root_cancel")
	}
	if err := cancelBotRoot(ctx, a, reason); err != nil {
		if closed, readErr := b.RootAssignmentByID(ctx, a.ID); readErr == nil && closed.State == orchmodel.AssignmentFailed && closed.Closure != nil && closed.Closure.Method == "cancelled" {
			return closed, true, nil
		}
		var refusal *botsvc.BotRootCloseRefusal
		if errors.As(err, &refusal) && refusal.Code == "session_not_found" {
			res, recErr := b.recordAssignmentOutcome(ctx, a.ID, "root_assignment.cancelled", func(x *orchmodel.RootAssignment) {
				if x.Closure != nil {
					return
				}
				x.State = orchmodel.AssignmentFailed
				x.Failure = "cancelled: " + reason
				x.Closure = &orchmodel.RootAssignmentClosure{TerminalID: a.Executor.TerminalID, Method: "cancelled", Forced: true, Safe: false, ClosedAt: b.tasks.Now().Unix()}
			})
			if recErr == nil {
				return res, false, nil
			}
		}
		return orchmodel.RootAssignment{}, false, brokerstate.AssistantFailure(pa.OutcomeUnknown, "root_cancel")
	}
	res, recErr := b.recordAssignmentOutcome(ctx, a.ID, "root_assignment.cancelled", func(x *orchmodel.RootAssignment) {
		if x.State == orchmodel.AssignmentFailed && x.Closure != nil && x.Closure.Method == "cancelled" {
			return
		}
		x.State = orchmodel.AssignmentFailed
		x.Failure = "cancelled: " + reason
		if x.Closure == nil {
			x.Closure = &orchmodel.RootAssignmentClosure{TerminalID: a.Executor.TerminalID, Method: "cancelled", Forced: true, Safe: false, ClosedAt: b.tasks.Now().Unix()}
		} else {
			x.Closure.Method = "cancelled"
			x.Closure.Forced = true
			x.Closure.Safe = false
		}
	})
	if recErr != nil {
		return orchmodel.RootAssignment{}, false, brokerstate.AssistantFailure(pa.OutcomeUnknown, "root_cancel")
	}
	return res, false, nil
}

// cancelRootViaCLI lets `clawdline task cancel <root-id> --reason ...` cancel
// a Bot-opened Root using the same owning-Bot / person authority as child cancel.
func (b *Coordination) cancelRootViaCLI(ctx context.Context, a orchmodel.RootAssignment, reason string, c CancelCaller) (Cancelled, error) {
	if a.BotOwner == nil {
		return Cancelled{}, orchmodel.Refuse(http.StatusNotFound, "task_not_found", "No task named "+a.ID+".")
	}
	who := ""
	switch {
	case c.Person:
		who = "the person"
	default:
		conversation := strings.TrimSpace(c.SessionID)
		if c.Capability != "" || conversation == "" {
			return Cancelled{}, orchmodel.Refuse(http.StatusForbidden, "not_task_root",
				"Only the person, from the console, or the Bot that opened this Root may cancel it.")
		}
		bot, ok := b.runtime.RunningBot(ctx, conversation)
		if !ok || bot.Key != a.BotOwner.Fence.Key {
			return Cancelled{}, orchmodel.Refuse(http.StatusForbidden, "not_task_root",
				"Only the person, from the console, or the Bot that opened this Root may cancel it.")
		}
		who = strings.TrimSpace(bot.Name)
		if who == "" {
			who = "its Bot"
		} else {
			who = "Bot " + who
		}
	}
	updated, replayed, err := b.CancelRootAssignment(ctx, a, reason)
	if err != nil {
		if pa.Code(err) == pa.Expired {
			return Cancelled{}, orchmodel.RefuseRawWith(http.StatusConflict, "task_already_terminal",
				"Root "+a.ID+" has already ended; there is nothing to cancel.", map[string]any{"state": a.State})
		}
		return Cancelled{}, orchmodel.Refuse(http.StatusServiceUnavailable, "root_cancel_failed", err.Error())
	}
	return Cancelled{
		Record: brokerstate.Record{
			ID:        updated.ID,
			Title:     updated.Label,
			Assistant: updated.Assistant,
			State:     orchmodel.StateCancelled,
			Verdict:   "Cancelled by " + who + ": " + reason,
		},
		Replayed: replayed,
	}, nil
}
