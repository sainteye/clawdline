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

func (s *ownedMCPServer) manageProjectMemoryTool(ctx context.Context, args json.RawMessage) (any, error) {
	tools, ok := s.tools.(app.LeadProjectMemoryTools)
	if !ok {
		return nil, refusal(pa.ScopeDenied, "lead_user_turn")
	}
	var q app.LeadProjectMemoryRequest
	if err := mcpDecode(args, &q); err != nil {
		return nil, refusal(pa.Invalid, "project_memory_arguments")
	}
	return tools.ManageProjectMemory(ctx, q)
}

func mcpLeadProjectMemoryTool() map[string]any {
	text := func(description string) map[string]string {
		return map[string]string{"type": "string", "description": description}
	}
	return map[string]any{
		"name": "manage_project_memory",
		"description": "Carry out the user's request to read or change a Project's shared memory, the entries `clawdline memory` and the app's Project memory page show every Session of that Project. " +
			"list without filters returns the resident entries and the groups; list with group returns that group's entries; list with query returns entries whose text contains it. show returns one entry in full. " +
			"add creates an entry; update changes the fields it names and keeps the rest; forget removes the entry. A change takes effect for Sessions launched afterwards. " +
			"A name and a group are lowercase letters, digits and single hyphens. A description is one line of at most 512 bytes; the body is required, at most 64 KiB. enforced_by and needs_judgment are each one line, and an entry has at most one of them; an empty value clears it. " +
			"Show an entry before you change or forget it, and change only what the user asked for.",
		"inputSchema": map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"action", "project"},
			"properties": map[string]any{
				"action":         map[string]any{"type": "string", "enum": []string{"list", "show", "add", "update", "forget"}},
				"project":        text("Registered Project ID, exact unique folder name, or absolute registered folder path."),
				"name":           text("The entry's name, for show, add, update and forget."),
				"query":          text("list only: text to search for."),
				"group":          text("list: the group to list. add and update: the entry's group; an empty value makes it resident."),
				"description":    text("One-line summary used to decide relevance."),
				"type":           map[string]any{"type": "string", "enum": []string{"user", "feedback", "project", "reference"}},
				"body":           text("The entry's complete text."),
				"enforced_by":    text("The test, lint, guard or hook that enforces the entry."),
				"needs_judgment": text("Why the entry cannot be checked mechanically."),
			},
		},
	}
}
