package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
)

// callbackDaemonEnv captures this daemon's installation-target environment so
// handed-off commands (such as dev install) operate on the same state dir,
// install root, XDG directories, and daemon port as the accepting daemon.
func (s *Server) callbackDaemonEnv() map[string]string {
	env := map[string]string{}
	if s.cfg.Dir != "" {
		env["CLAWDLINE_NEXT_DIR"] = s.cfg.Dir
	}
	if s.cfg.Port > 0 {
		env["CLAWDLINE_NEXT_PORT"] = strconv.Itoa(s.cfg.Port)
	} else if v := os.Getenv("CLAWDLINE_NEXT_PORT"); v != "" {
		env["CLAWDLINE_NEXT_PORT"] = v
	}
	if s.cfg.Host != "" {
		env["CLAWDLINE_NEXT_HOST"] = s.cfg.Host
	}
	for _, k := range []string{
		"CLAWDLINE_NEXT_INSTALL_ROOT",
		"CLAWDLINE_NEXT_BIN_DIR",
		"XDG_CONFIG_HOME",
		"XDG_DATA_HOME",
		"XDG_STATE_HOME",
		"XDG_RUNTIME_DIR",
	} {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	return env
}

// brokerCallback is POST /v1/orchestrator/callbacks: a root hands a command
// to the daemon and ends its turn; the command's exit wakes it with the same
// completion notice a finished child sends (orchestrator/callback.go).
//
// It needs the orchestrator token, as a dispatch does. That is no new
// privilege: the same token already starts children that run any command.
func (s *Server) brokerCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "A callback is started with POST.")
		return
	}
	if !machineAuthed(r) {
		writeAuthRefusal(w, http.StatusForbidden, "forbidden", "Starting a callback needs the orchestrator token.")
		return
	}
	var body struct {
		TaskID         string            `json:"task_id"`
		Intent         string            `json:"intent"`
		Title          string            `json:"title"`
		Argv           []string          `json:"argv"`
		Dir            string            `json:"dir"`
		Env            map[string]string `json:"env"`
		TimeoutMinutes int               `json:"timeout_minutes"`
		WorkID         string            `json:"work_id"`
		Root           struct {
			SessionID string `json:"session_id"`
			Assistant string `json:"assistant"`
			Label     string `json:"label"`
		} `json:"root"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeRawRefusal(w, http.StatusBadRequest, "bad_request",
			"The body is {task_id, intent?, title, argv, dir, env?, timeout_minutes?, work_id?, root: {session_id, assistant}}: "+err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	out, err := s.broker.StartCallback(ctx, orchestrator.CallbackRequest{
		TaskID: body.TaskID, Intent: body.Intent, Title: body.Title, Argv: body.Argv, Dir: body.Dir, Env: body.Env,
		TimeoutMinutes: body.TimeoutMinutes, WorkID: body.WorkID,
		Root: orchestrator.RootRef{SessionID: body.Root.SessionID, Assistant: body.Root.Assistant, Label: body.Root.Label},
	})
	if err != nil {
		writeWorkCommunicationRefusal(w, err, "callback")
		return
	}
	writeJSON(w, contract.BrokerDispatchResult{
		OK: true, Task: s.brokerTaskRow(ctx, out.Record), Replayed: out.Replayed, Warnings: brokerWarnings(out.Warnings),
	})
}

func workArgumentDetails(code string) map[string]any {
	field, next := workCommunicationRemedy("request", code)
	return map[string]any{"field": field, "next_step": next}
}

// writeWorkCommunicationRefusal preserves typed broker refusals while adding
// enough context for a caller to correct or safely retry the command.
func writeWorkCommunicationRefusal(w http.ResponseWriter, err error, operation string) {
	var ref orchestrator.Refusal
	if !errors.As(err, &ref) {
		writeBrokerError(w, err)
		return
	}
	extra := map[string]any{}
	for key, value := range ref.Extra {
		extra[key] = value
	}
	field, next := workCommunicationRemedy(operation, ref.Code)
	if _, has := extra["field"]; !has {
		extra["field"] = field
	}
	if _, has := extra["next_step"]; !has {
		extra["next_step"] = next
	}
	ref.Extra = extra
	writeBrokerRefusal(w, ref)
}

func workCommunicationRemedy(operation, code string) (field, next string) {
	switch code {
	case "forbidden", "unauthorized":
		return "credential", "Use the authenticated Clawdline command from the original Session. / 請回到原工作階段執行有憑證的 Clawdline 指令。"
	case "not_found", "task_unreadable":
		return "task_id", "Verify the task ID and read its current state with clawdline task show. / 請核對任務 ID，再用 clawdline task show 查看狀態。"
	case "result_not_written", "result_rejected", "result_unreadable", "work_report_missing":
		return "result", "Use the task directory and run clawdline task finish with the current report instructions. / 請到任務目錄依本輪指示執行 clawdline task finish。"
	case "work_report_round", "work_continuation_disabled", "already_done", "work_close_amendment":
		return "report_round", "Check the last task result. To change only the close decision for a finished Bot task, use clawdline session report --task-dir <dir> --close-revision <revision> --summary \"Ready to close.\" --close ready. / 請查看最後一份結果。只需更正已完成 Bot 任務的關閉決策時，請在原工作階段執行上述指令。"
	case "work_close_invalid":
		return "close", "Use ready, or keep with a reason and optional until landing. / 請選 ready，或選 keep 並附原因，必要時指定等到落地。"
	case "work_landing_invalid":
		return "landing", "Pass the full commit ID from a clean checkout. / 請在乾淨的工作目錄提供完整 commit ID。"
	case "child_session":
		return "session", "Report the current task round with clawdline task finish. / 請用 clawdline task finish 回報目前的任務輪次。"
	case "session_unbound", "session_not_found":
		return "session", "Run from the original open Session after its conversation is identified. / 請等 daemon 辨識對話後，回到原本開著的工作階段執行。"
	case "bot_turn_ended", "bot_callback_origin_refused", "bot_callback_peer_request_refused", "bot_callback_restart_recovery_refused", "bot_callback_routine_refused":
		return "root.session_id", "Start the callback from an active turn with the required permission. / 請從具備權限且進行中的回合啟動 callback。"
	case "bot_callback_not_granted", "bot_dispatch_unavailable":
		return "callback_permission", "Check that the Bot belongs to an enabled repository Project and can execute commands. / 請確認 Bot 所屬的儲存庫專案已啟用，且 Bot 可執行指令。"
	case "bot_callback_cross_project_refused", "callback_dir_unavailable":
		return "dir", "Use an available directory in the Bot's own repository or linked worktree. / 請使用 Bot 自己的儲存庫或連結工作樹中的可用目錄。"
	case "callback_capacity":
		return "callback_capacity", "Wait for a callback to finish before retrying. / 請等一個 callback 完成後再重試。"
	case "callback_conflict", "intent_conflict", "task_exists":
		return "task_id", "Replay the same request under its original ID, or use a different ID for a new command. / 同一請求請用原 ID 和原參數，新的指令才使用新 ID。"
	case "root_session_required":
		return "root.session_id", "Use the calling Session's conversation ID. / 請使用呼叫端工作階段的對話 ID。"
	case "root_assistant_required":
		return "root.assistant", "Use the assistant attached to the calling Session. / 請填呼叫端工作階段所用的助理。"
	case "no_callback_capability":
		return "callback", "Use a machine that supports tracked background commands. / 請使用支援可追蹤背景指令的機器。"
	default:
		return operation, "Check the daemon's reason and the original request before retrying. / 重試前請核對 daemon 回傳的原因及原始請求。"
	}
}
