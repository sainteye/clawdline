package mcp

import (
	"context"
	"encoding/json"
	"strings"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (s *ownedMCPServer) playbookTool(ctx context.Context, name string, args json.RawMessage) (any, error) {
	if name == "read_charter" {
		tools, ok := s.tools.(app.CharterReadTools)
		if !ok {
			return nil, refusal(pa.ScopeDenied, "charter_project")
		}
		var q struct {
			Project string `json:"project"`
		}
		if err := mcpDecode(mcpEmpty(args), &q); err != nil {
			return nil, refusal(pa.Invalid, "charter_read")
		}
		return tools.ReadCharter(ctx, q.Project)
	}
	tools, ok := s.tools.(app.PlaybookTools)
	if !ok {
		return nil, refusal(pa.ScopeDenied, "charter_project")
	}
	switch name {
	case "read_playbooks":
		var q struct {
			Project string `json:"project"`
			ID      string `json:"id"`
		}
		if err := mcpDecode(mcpEmpty(args), &q); err != nil {
			return nil, refusal(pa.Invalid, "playbook_read")
		}
		return tools.ReadPlaybooks(ctx, q.Project, q.ID)
	case "propose_playbook_edit":
		var q struct {
			app.PlaybookEdit
			Text *string `json:"text"`
		}
		if err := mcpDecode(args, &q); err != nil || q.Text == nil || strings.TrimSpace(q.Reason) == "" {
			return nil, refusal(pa.Invalid, "playbook_edit")
		}
		q.PlaybookEdit.Text = *q.Text
		p, err := tools.ProposePlaybookEdit(ctx, q.PlaybookEdit)
		return map[string]any{"id": p.ID, "base_version": p.BaseVersion, "state": "waiting_for_person"}, err
	default:
		return nil, refusal(pa.Unsupported, "playbook_tool")
	}
}

func mcpPlaybookTools() []any {
	return []any{
		map[string]any{
			"name":        "read_charter",
			"description": "Read a Project's current team charter text, workflow and version. Omit project for your own Project, or pass a Project ID, folder name or path on this machine.",
			"inputSchema": map[string]any{
				"type": "object", "additionalProperties": false,
				"properties": map[string]any{"project": map[string]string{"type": "string"}},
			},
		},
		map[string]any{
			"name":        "read_playbooks",
			"description": "List Playbooks in a Project's team charter with IDs and version. Omit project for your own Project; pass id to read one Playbook's full text.",
			"inputSchema": map[string]any{
				"type": "object", "additionalProperties": false,
				"properties": map[string]any{
					"project": map[string]string{"type": "string"},
					"id":      map[string]string{"type": "string"},
				},
			},
		},
		map[string]any{
			"name":        "propose_playbook_edit",
			"description": "Propose a title and full Markdown text for an existing Playbook. Omit project for your own Project, or pass the same project used in read_playbooks. The person applies it on the charter page.",
			"inputSchema": map[string]any{
				"type": "object", "additionalProperties": false,
				"properties": map[string]any{
					"project":      map[string]string{"type": "string"},
					"id":           map[string]string{"type": "string"},
					"base_version": map[string]any{"type": "integer", "minimum": 1},
					"title":        map[string]string{"type": "string"},
					"text":         map[string]string{"type": "string"},
					"reason":       map[string]string{"type": "string", "description": "One sentence describing the requested edit for the charter history."},
				},
				"required": []string{"id", "base_version", "title", "text", "reason"},
			},
		},
	}
}

func (s *ownedMCPServer) charterTools(ctx context.Context) []any {
	var list []any
	if lead, ok := s.tools.(app.LeadCharterTools); ok && lead.LeadCharterAvailable(ctx) == nil {
		list = append(list, mcpLeadCharterTool())
	}
	if lead, ok := s.tools.(app.LeadProjectMemoryTools); ok && lead.LeadProjectMemoryAvailable(ctx) == nil {
		list = append(list, mcpLeadProjectMemoryTool())
	}
	if charter, ok := s.tools.(app.CharterTools); ok && charter.CharterProposalAvailable(ctx) == nil {
		list = append(list, mcpCharterTool())
		if _, ok := s.tools.(app.CharterWorkflowTools); ok {
			list = append(list, mcpCharterWorkflowTool())
		}
	}
	if playbooks, ok := s.tools.(app.PlaybookTools); ok && playbooks.PlaybooksAvailable(ctx) == nil {
		list = append(list, mcpPlaybookTools()...)
	}
	if conflicts, ok := s.tools.(app.CharterConflictTools); ok && conflicts.CharterConflictAvailable(ctx) == nil {
		list = append(list, mcpCharterConflictTool())
	}
	return list
}
