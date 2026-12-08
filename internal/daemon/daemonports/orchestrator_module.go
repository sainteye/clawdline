package daemonports

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/coordinator"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func workArgumentDetails(code string) map[string]any {
	field, next := workCommunicationRemedy("request", code)
	return map[string]any{"field": field, "next_step": next}
}

// writeWorkCommunicationRefusal preserves typed broker refusals while adding
// enough context for a caller to correct or safely retry the command.
func writeWorkCommunicationRefusal(w http.ResponseWriter, err error, operation string) {
	var ref model.Refusal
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
	httptransport.WriteBrokerRefusal(w, ref)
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

// DecodeClosed reads a closed JSON body whose keys must all be in allowed.
func DecodeClosed(w http.ResponseWriter, r *http.Request, into any, allowed ...string) bool {
	return decodeClosed(w, r, into, allowed...)
}

// BrokerWarnings converts broker warnings to their wire form.
func BrokerWarnings(in []dispatchsvc.Warning) []contract.BrokerWarning { return brokerWarnings(in) }

// decodeClosed reads a closed JSON body: every key must be one of allowed.
func decodeClosed(w http.ResponseWriter, r *http.Request, into any, allowed ...string) bool {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		httptransport.WriteBrokerRefusal(w, model.Refusal{Status: http.StatusBadRequest, Code: "bad_request",
			Message: "The body must be one JSON object."})
		return false
	}
	ok := map[string]bool{}
	for _, k := range allowed {
		ok[k] = true
	}
	unknown := []string{}
	for k := range raw {
		if !ok[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		httptransport.WriteBrokerRefusal(w, model.Refusal{Status: http.StatusBadRequest, Code: "bad_request",
			Message: "Unknown field(s): " + strings.Join(sortedStrings(unknown), ", ") + ".", RawMessage: true})
		return false
	}
	encoded, _ := json.Marshal(raw)
	if err := json.Unmarshal(encoded, into); err != nil {
		httptransport.WriteBrokerRefusal(w, model.Refusal{Status: http.StatusBadRequest, Code: "bad_request",
			Message: "A field has the wrong type: " + err.Error(), RawMessage: true})
		return false
	}
	return true
}

func writeCoordinatorError(w http.ResponseWriter, err error) {
	var ref app.RoleRefusal
	if errors.As(err, &ref) {
		httptransport.WriteBrokerRefusal(w, model.Refusal{Status: ref.Status, Code: ref.Code, Message: ref.Message, RawMessage: ref.RawMessage, Extra: ref.Extra})
		return
	}
	writeBrokerError(w, err)
}

// OrchestratorHooks lets core Session and diagnostics paths call the coordination module.
type OrchestratorHooks struct {
	MatchRootWorkProcess     func(model.RootAssignment, ownrecords.Live) bool
	OwnChild                 func(brokerstate.Record, ownrecords.Live) bool
	OwnOverlay               func(context.Context, []ownrecords.Live) (ownrecords.Own, error)
	OwnOverlayOf             func(context.Context, []ownrecords.Live, []brokerstate.Record, []outboxsvc.Unreadable, error) (ownrecords.Own, error)
	LifecycleEvidence        func() projects.TaskEvidence
	TaskProjectDirs          func() []string
	TaskPage                 func(context.Context, int, int) (contract.TaskList, error)
	BrokerDiagnostics        func(context.Context) *contract.BrokerDiagnostics
	StartBroker              func(context.Context)
	StartWorkGateCoordinator func(context.Context)

	OwnCrown         func(*coordinator.Record, ownrecords.Live) *contract.SessionCoordinator
	StartCoordinator func(http.ResponseWriter, *http.Request, string)
	PrepareWorkflow  func(context.Context, string, string, string, projects.LaunchAudience) (workflowlaunch.Prepared, error)
	FillWorkflowInfo func(context.Context, session.Session, *contract.SessionInfo)
	LowDiskSources   func(context.Context) []capacity.DiskSource
}

// OrchestratorStartedAt is the process epoch reported in broker diagnostics.
func OrchestratorStartedAt() int64 { return epoch }

// WireMover projects a domain mover to the shared HTTP contract.
func WireMover(m task.Mover) contract.Mover { return wireMover(m) }

// AdmitOpening acquires the shared terminal-open admission slot.
func AdmitOpening(w http.ResponseWriter, r *http.Request) (func(), bool) { return admitOpening(w, r) }

// WriteStartRefusal writes a Session start refusal.
func WriteStartRefusal(w http.ResponseWriter, err error) { writeStartRefusal(w, err) }

// WriteCoordinatorError preserves the origin and metadata of role refusals.
func WriteCoordinatorError(w http.ResponseWriter, err error) { writeCoordinatorError(w, err) }

// WriteWorkCommunicationRefusal contextualizes refusals from work communication routes.
func WriteWorkCommunicationRefusal(w http.ResponseWriter, err error, operation string) {
	writeWorkCommunicationRefusal(w, err, operation)
}

// taskSecret is the credential a child presents. Header only on the two routes
// where the Swift app accepts nothing else; the body is read by the caller for
// the two where it does.
func taskSecret(r *http.Request) string {
	return strings.TrimSpace(r.Header.Get("X-Clawdline-Task-Secret"))
}

func brokerWarnings(in []dispatchsvc.Warning) []contract.BrokerWarning {
	if len(in) == 0 {
		return nil
	}
	out := make([]contract.BrokerWarning, 0, len(in))
	for _, w := range in {
		out = append(out, contract.BrokerWarning{
			Code: w.Code, Message: w.Message, Task: w.Task,
			Paths: w.Paths, AgeSeconds: int64(w.Age), RootKey: w.RootKey,
		})
	}
	return out
}

// writeBrokerError sends a typed refusal in the Swift app's envelope, with the
// extras merged inside `error` where the Swift app puts them.
func writeBrokerError(w http.ResponseWriter, err error) {
	if ref, ok := err.(model.Refusal); ok {
		httptransport.WriteBrokerRefusal(w, ref)
		return
	}
	httptransport.WriteRawAuthRefusal(w, http.StatusInternalServerError, "internal", err.Error())
}

func sortedStrings(in []string) []string {
	out := append([]string{}, in...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// CallbackDaemonEnv captures this daemon's installation-target environment so
// handed-off commands (such as dev install) operate on the same state dir,
// install root, XDG directories, and daemon port as the accepting daemon.
func CallbackDaemonEnv(cfg config.Config) map[string]string {
	env := map[string]string{}
	if cfg.Dir != "" {
		env["CLAWDLINE_NEXT_DIR"] = cfg.Dir
	}
	if cfg.Port > 0 {
		env["CLAWDLINE_NEXT_PORT"] = strconv.Itoa(cfg.Port)
	} else if v := os.Getenv("CLAWDLINE_NEXT_PORT"); v != "" {
		env["CLAWDLINE_NEXT_PORT"] = v
	}
	if cfg.Host != "" {
		env["CLAWDLINE_NEXT_HOST"] = cfg.Host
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
