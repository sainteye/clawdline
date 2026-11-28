package projectassistantacp

import (
	"context"
	"encoding/json"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const workContinuationDescription = "With bot_work_continuation enabled, each child report wakes a review turn. Use message_work on the same task_id to continue or close."

const mcpMessageWorkDescription = "Guide your work Session with task_id, text (8,192 UTF-8 bytes max) and idempotency_key. The worker sees it as guidance, not as the user's authorization. From awaiting_dispatcher this resumes the same Session and worktree. To close, send only task_id, close: true and report_round. Repeating close checks its stop receipt. Reuse the original key on uncertain delivery. Delivered means the worker's input took the text."

func mcpMessageWorkTool() any {
	text := map[string]any{"type": "string", "minLength": 1}
	return map[string]any{"name": "message_work", "description": mcpMessageWorkDescription, "inputSchema": map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"task_id"},
		"oneOf": []any{
			map[string]any{"required": []string{"text", "idempotency_key"}, "properties": map[string]any{"close": map[string]any{"const": false}},
				"not": map[string]any{"required": []string{"report_round"}}},
			map[string]any{"required": []string{"close", "report_round"}, "properties": map[string]any{"close": map[string]any{"const": true}},
				"not": map[string]any{"anyOf": []any{map[string]any{"required": []string{"text"}}, map[string]any{"required": []string{"idempotency_key"}}}}},
		},
		"properties": map[string]any{
			"task_id":         text,
			"text":            map[string]any{"type": "string", "minLength": 1, "maxLength": pa.MaxWorkMessageBytes},
			"idempotency_key": text,
			"close":           map[string]any{"type": "boolean"},
			"report_round":    map[string]any{"type": "integer", "minimum": 1, "maximum": pa.MaxWorkContinuations + 1},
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
	}
	if mcpDecode(arguments, &q) != nil || q.TaskID == "" {
		return nil, refusal(pa.Invalid, "mcp_message_work")
	}
	if q.Close {
		if q.Text != nil || q.ID != nil || q.Round == nil || *q.Round < 1 || *q.Round > pa.MaxWorkContinuations+1 {
			return nil, refusal(pa.Invalid, "mcp_message_work")
		}
		tools, ok := s.tools.(app.WorkCloseTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "work_continuation")
		}
		return tools.CloseWork(ctx, q.TaskID, *q.Round)
	}
	if q.ID == nil || *q.ID == "" || q.Text == nil || q.Round != nil {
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
