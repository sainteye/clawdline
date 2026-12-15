package mcp

import (
	"context"
	"encoding/json"
	"strings"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const WorkContinuationDescription = "In awaiting_dispatcher, use message_work to resume or close."

const mcpMessageWorkDescription = "Control a Root or child work Session in one of three mutually exclusive modes (never combine text, close: true, and cancel: true in the same call): " +
	"(1) Guide or resume: pass task_id, text (8,192 UTF-8 bytes max), and idempotency_key (omit close, cancel, report_round, reason). The worker sees text as guidance, not as the user's authorization. From awaiting_dispatcher, or after a task finished while its Session is still open, it resumes the same Session. " +
	"(2) Close after reporting/completion: pass task_id and close: true (optional report_round; omit text, cancel, reason). For a child in awaiting_dispatcher or a finished child (including failed reports), this settles review, requests audited Session close, and removes its clean worktree once landed, proven to have nothing to land, or recorded as abandoned. Calling close: true while a child is still executing returns pa_work_still_executing — use cancel: true instead to abort it. For a Root you opened, close: true requests an audited safe close of the current delivery. close_scheduled: true means Clawdline will retry when the Session is idle and its viewer lease ends. Use work_status to check the Session. " +
	"(3) Cancel a running work Session or explicitly end a reported Root whose audited close was refused: pass task_id, cancel: true, and reason (1-500 bytes, optional idempotency_key; omit text, close, report_round). Stops the worker, closes its terminal or ACP session, releases its claims, and preserves any commits on the branch for landing; repeating cancel on the same cancelled task is idempotent. " +
	"Reuse the same key and text to check a message receipt. If a terminal write cannot be confirmed, call work_status(task_id) before sending again. Delivered means the worker's input took the text."

func mcpMessageWorkTool() any {
	text := map[string]any{"type": "string", "minLength": 1}
	return map[string]any{"name": "message_work", "description": mcpMessageWorkDescription, "inputSchema": map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"task_id"},
		"properties": map[string]any{
			"task_id":         text,
			"text":            map[string]any{"type": "string", "minLength": 1, "maxLength": pa.MaxWorkMessageBytes, "description": "Message mode only (requires idempotency_key; mutually exclusive with close: true and cancel: true)."},
			"idempotency_key": map[string]any{"type": "string", "minLength": 1, "description": "Required in message mode; optional in close or cancel mode."},
			"close":           map[string]any{"type": "boolean", "description": "Close mode only: settle an awaiting_dispatcher child or request audited close of a finished Root (mutually exclusive with text and cancel: true)."},
			"report_round":    map[string]any{"type": "integer", "minimum": 1, "maximum": pa.MaxWorkContinuations + 1, "description": "Optional in close mode for a child task; omit in message and cancel modes."},
			"cancel":          map[string]any{"type": "boolean", "description": "Cancel mode only: abort a work Session or end a reported Root, close its terminal/ACP session, release claims, and preserve branch commits (requires reason; mutually exclusive with text and close: true)."},
			"reason":          map[string]any{"type": "string", "minLength": 1, "maxLength": 500, "description": "Required in cancel mode: short reason for aborting the work Session (mutually exclusive with message and close modes)."},
		},
	}}
}

func (s *ownedMCPServer) messageWork(ctx context.Context, arguments json.RawMessage) (any, error) {
	var q struct {
		TaskID string  `json:"task_id"`
		Text   *string `json:"text"`
		ID     *string `json:"idempotency_key"`
		Close  bool    `json:"close"`
		Round  *int    `json:"report_round"`
		Cancel bool    `json:"cancel"`
		Reason *string `json:"reason"`
	}
	if mcpDecode(arguments, &q) != nil || q.TaskID == "" {
		return nil, refusal(pa.Invalid, "mcp_message_work")
	}
	if q.Close && q.Cancel ||
		q.Close && (q.Text != nil || q.Reason != nil) ||
		q.Cancel && (q.Text != nil || q.Round != nil) ||
		(!q.Close && !q.Cancel && (q.Round != nil || q.Reason != nil)) {
		return nil, refusal(pa.Invalid, "work_message_mode_conflict")
	}
	if q.Cancel {
		if q.Reason == nil || strings.TrimSpace(*q.Reason) == "" {
			return nil, refusal(pa.Invalid, "cancel_reason")
		}
		tools, ok := s.tools.(app.WorkCancelTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "work_cancel")
		}
		key := ""
		if q.ID != nil {
			key = *q.ID
		}
		return tools.CancelWork(ctx, q.TaskID, *q.Reason, key)
	}
	if q.Close {
		// An idempotency key is accepted and ignored: a close is idempotent
		// by itself. A missing report_round closes the current round.
		round := 0
		if q.Round != nil {
			round = *q.Round
		}
		if round < 0 || round > pa.MaxWorkContinuations+1 {
			return nil, refusal(pa.Invalid, "mcp_message_work")
		}
		tools, ok := s.tools.(app.WorkCloseTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "work_continuation")
		}
		return tools.CloseWork(ctx, q.TaskID, round)
	}
	if q.ID == nil || *q.ID == "" || q.Text == nil {
		return nil, refusal(pa.Invalid, "mcp_message_work")
	}
	if err := pa.ValidateWorkMessage(*q.Text); err != nil {
		return nil, err
	}
	tools, ok := s.tools.(app.WorkMessageTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "message_work")
	}
	receipt, err := tools.MessageWork(ctx, q.TaskID, *q.Text, *q.ID)
	if err != nil {
		return nil, err
	}
	return receipt, nil
}
