package projectassistantacp

import (
	"context"
	"encoding/json"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const workContinuationDescription = "In awaiting_dispatcher, use message_work to resume or close."

const mcpMessageWorkDescription = "Guide a running Root or child work Session: task_id, text (8,192 UTF-8 bytes max), idempotency_key. The worker sees it as guidance, not as the user's authorization. From awaiting_dispatcher, or after the task finished while its Session is still open, it resumes the same Session. After review and integration (or for completed read-only/no-change work), send task_id and close: true. For a child, this finishes review and immediately requests audited Session close once landed or proven to have nothing to land (or lets automatic close finish after safety checks). For a Root you opened, it requests an audited close. Reuse the same key and text to check the receipt. If the terminal write cannot be confirmed, call work_status with task_id to inspect the Session's live state and last output before sending anything again. Delivered means the worker's input took the text."

func mcpMessageWorkTool() any {
	text := map[string]any{"type": "string", "minLength": 1}
	return map[string]any{"name": "message_work", "description": mcpMessageWorkDescription, "inputSchema": map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"task_id"},
		"oneOf": []any{
			map[string]any{"required": []string{"text", "idempotency_key"}, "properties": map[string]any{"close": map[string]any{"const": false}},
				"not": map[string]any{"required": []string{"report_round"}}},
			map[string]any{"required": []string{"close"}, "properties": map[string]any{"close": map[string]any{"const": true}},
				"not": map[string]any{"required": []string{"text"}}},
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
		// An idempotency key is accepted and ignored: a close is idempotent
		// by itself. A missing report_round closes the current round.
		round := 0
		if q.Round != nil {
			round = *q.Round
		}
		if q.Text != nil || round < 0 || round > pa.MaxWorkContinuations+1 {
			return nil, refusal(pa.Invalid, "mcp_message_work")
		}
		tools, ok := s.tools.(app.WorkCloseTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "work_continuation")
		}
		return tools.CloseWork(ctx, q.TaskID, round)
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
