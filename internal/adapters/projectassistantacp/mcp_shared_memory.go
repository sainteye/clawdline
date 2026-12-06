package projectassistantacp

import (
	"context"
	"encoding/json"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const sharedMemoryTool = "manage_shared_memory"

func mcpSharedMemoryTool() map[string]any {
	return map[string]any{
		"name": sharedMemoryTool,
		"description": "Read or maintain Bots settings → Shared memory for all Bots on this machine. This is the machine-wide store, separate from one Bot's memory or Project memory. " +
			"Read first to get the document version. Save adds or updates one entry by id; omit scope to apply a new entry to all Projects or retain an existing entry's scope. Delete by id. " +
			"For an explicit request to change the reply language of all Bots, use set_reply_language. Use a supported language tag (zh-Hant for Taiwan Traditional Chinese) or an empty string to follow the machine's product language. " +
			"Only change settings when the person directly asks in their own turn. If a write's result is unclear, read again before retrying.",
		"inputSchema": map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"action"},
			"properties": map[string]any{
				"action":           map[string]any{"type": "string", "enum": []string{"read", "save", "delete", "set_reply_language"}},
				"expected_version": map[string]any{"type": "integer", "description": "The version from read, required for writes."},
				"id":               map[string]any{"type": "string", "description": "Entry id. Use letters, digits, underscores or hyphens."},
				"text":             map[string]any{"type": "string"},
				"scope": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"all"},
					"properties": map[string]any{
						"all":      map[string]any{"type": "boolean"},
						"projects": map[string]any{"type": "array", "items": map[string]string{"type": "string"}},
					}},
				"reply_language": map[string]any{"type": "string"},
			},
		},
	}
}

func (s *ownedMCPServer) manageSharedMemoryTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	tool, ok := s.tools.(app.SharedMemoryTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "shared_memory")
	}
	var q app.SharedMemoryRequest
	if mcpDecode(arguments, &q) != nil {
		return nil, refusal(pa.Invalid, "shared_memory_arguments")
	}
	return tool.ManageSharedMemory(ctx, q)
}
