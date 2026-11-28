package projectassistantacp

import (
	"context"
	"encoding/json"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (s *ownedMCPServer) manageProjectCharterTool(ctx context.Context, args json.RawMessage) (any, error) {
	tools, ok := s.tools.(app.LeadCharterTools)
	if !ok {
		return nil, refusal(pa.ScopeDenied, "lead_user_turn")
	}
	var q app.LeadCharterRequest
	if err := mcpDecode(args, &q); err != nil {
		return nil, refusal(pa.Invalid, "charter_arguments")
	}
	return tools.ManageProjectCharter(ctx, q)
}

func mcpLeadCharterTool() map[string]any {
	return map[string]any{
		"name":        "manage_project_charter",
		"description": "Carry out the user's requested charter, workflow or Playbook edit. Read the Project first, optionally with playbook_id for its full text. Save the complete changed part using the current base_version. A save takes effect immediately and returns the next version. On stale_version, reread and reconcile. dismiss_proposal (proposal_id from list_proposals) dismisses a pending proposal when the user asks.",
		"inputSchema": map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"action", "project"},
			"properties": map[string]any{
				"action": map[string]any{"type": "string", "enum": []string{"read", "save_text", "save_workflow", "save_playbook", "list_proposals", "dismiss_proposal"},
					"description": "save_text takes text; save_workflow takes workflow; save_playbook takes playbook_id, title and text."},
				"project":      map[string]any{"type": "string", "description": "Registered Project ID, exact unique folder name, or absolute registered folder path."},
				"base_version": map[string]any{"type": "integer", "minimum": 0},
				"text":         map[string]string{"type": "string"},
				"workflow":     map[string]any{"type": "object", "description": "Complete graph in the format of propose_charter_workflow."},
				"playbook_id":  map[string]string{"type": "string"},
				"title":        map[string]string{"type": "string"},
				"reason":       map[string]any{"type": "string", "description": "One line describing the change for the version history."},
				"proposal_id":  map[string]string{"type": "string"},
			},
		},
	}
}
