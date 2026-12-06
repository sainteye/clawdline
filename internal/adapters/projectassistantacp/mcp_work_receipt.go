package projectassistantacp

import (
	"context"
	"encoding/json"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const workStatusDescription = "Read work this Bot or another Bot of its Project dispatched (peer-origin work is scoped to the dispatching Bot only); it cannot grant human approval. " +
	"Use task_id for an explicit status question, to inspect resolved agent/model/effort, the report body (report), attached report_files metadata, and the work Session's live state (session.state, idle_seconds, expected_report_round, delivery_unknown, and quoted untrusted last_output), or for receipt recovery. " +
	"To read the full UTF-8 text of a report file the worker explicitly attached, pass task_id and report_file set to one exact filename from report_files (only attached files can be read). " +
	"End your turn while work runs; the daemon brings back the result automatically. After dispatch_work answered pa_outcome_unknown without a task_id, give the same idempotency_key instead: " +
	"state accepted returns the task_id, work, report, and live session observation; not_accepted means safe_to_resend_same_key, so resend the same key and content once; " +
	"preparing means admission is still in progress; failed means admission ended in refusal; undetermined is unsafe to resend. An unknown key returns pa_not_found. In awaiting_dispatcher, the worker waits until review_deadline. Use message_work to resume it or close report_round."

func mcpWorkStatusTool(tool func(string, string, map[string]any, ...string) any) any {
	text := map[string]any{"type": "string", "minLength": 1}
	return tool("work_status", workStatusDescription, map[string]any{
		"task_id":         text,
		"idempotency_key": text,
		"report_file":     map[string]any{"type": "string", "minLength": 1, "description": "Optional (with task_id): exact filename from work_status's report_files list to read its copied UTF-8 text/markdown content."},
	})
}

// workStatus reads by task_id, or by the dispatcher's own idempotency key.
// The Bot identity behind the key is the host's authenticated fence.
func (s *ownedMCPServer) workStatus(ctx context.Context, arguments json.RawMessage) (any, error) {
	var q struct {
		TaskID     string `json:"task_id"`
		Key        string `json:"idempotency_key"`
		ReportFile string `json:"report_file"`
	}
	if mcpDecode(arguments, &q) != nil || (q.TaskID == "") == (q.Key == "") || (q.ReportFile != "" && q.TaskID == "") {
		return nil, refusal(pa.Invalid, "mcp_work")
	}
	if q.ReportFile != "" {
		reader, ok := s.tools.(app.WorkReportFileTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "work_report_files")
		}
		return reader.ReadWorkReportFile(ctx, q.TaskID, q.ReportFile)
	}
	if q.TaskID != "" {
		if observer, ok := s.tools.(app.WorkSessionObservationTools); ok {
			return observer.WorkStatusWithSession(ctx, q.TaskID)
		}
		return s.tools.Status(ctx, q.TaskID)
	}
	tools, ok := s.tools.(app.WorkReceiptTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "work_receipt")
	}
	return tools.WorkReceipt(ctx, q.Key)
}

func (s *ownedMCPServer) workTool(ctx context.Context, name string, arguments json.RawMessage) (any, error) {
	switch name {
	case "message_work":
		return s.messageWork(ctx, arguments)
	case "work_status":
		return s.workStatus(ctx, arguments)
	default:
		return s.listProjects(ctx, arguments)
	}
}

func (s *ownedMCPServer) listProjects(ctx context.Context, arguments json.RawMessage) (any, error) {
	if mcpDecode(mcpEmpty(arguments), &struct{}{}) != nil {
		return nil, refusal(pa.Invalid, "list_projects_arguments")
	}
	tools, ok := s.tools.(app.ProjectListTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "list_projects")
	}
	list, err := tools.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"projects": list}, nil
}

func dispatchRefusalReason(arguments json.RawMessage, code, field string) string {
	switch field {
	case "work_title":
		if code == string(pa.Invalid) {
			return dispatchTitleReason(arguments)
		}
	case "mcp_dispatch":
		var q dispatchWorkArgs
		if mcpDecode(arguments, &q) != nil {
			return "Provide valid dispatch_work arguments, including idempotency_key, title, brief and claims."
		}
		switch {
		case q.Claims == nil:
			return "Add claims: [] for read-only work, or list the exact files to change."
		case q.ID == "":
			return "Add a stable idempotency_key."
		case q.Brief == "":
			return "Add a brief that states the scope of the work."
		}
	case "dispatch_kind":
		return "Pick the kind from allowed whose name and hint fit this work, and resend the same call with kind set to that name exactly (without the hint in parentheses). Use none only when no kind fits; it runs the saved default agent."
	case "dispatch_project_direct":
		return "Omit project to use your own repository Project. To use another Project, the person must address the request to you directly or assign it to you in the group."
	case "dispatch_project":
		if code == string(pa.Invalid) {
			return "Omit project to use your own Project, or provide an exact registered repository folder name or absolute path."
		}
		if code == string(pa.Declined) {
			return "The person declined dispatch into this Project. Continue in your own Project if the work fits there."
		}
	case "dispatch_policy":
		return "Dispatch requires an enabled policy and a repository Project. From a personal workspace, specify project in a turn assigned by the person."
	case "continue_on_completion":
		return "Omit continue_on_completion. The work result still returns to your chat."
	case "board_item_id":
		return "Use the full UUID of a Board item in the destination Project, or omit board_item_id."
	case "dispatch_root_origin":
		return "Ask the person to address the Root request to you directly or assign it to you in the group. Use mode child for scoped work you will review yourself."
	case "work_preparing":
		return "Admission of this key is in progress. Read work_status with the original idempotency_key."
	case "work_admission_failed":
		return "This key has a recorded admission failure. Check why the original dispatch was refused before issuing another dispatch."
	case "peer_dispatch":
		return "Ask the user to request the work directly in your chat on this machine."
	}
	return ""
}
