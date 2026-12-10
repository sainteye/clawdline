package mcp

import (
	"context"
	"encoding/json"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// charterTool records the lead's charter proposal; it changes nothing until
// the person applies it.
func (s *ownedMCPServer) charterTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	charter, ok := s.tools.(app.CharterTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "charter_tools")
	}
	var q app.CharterEditProposal
	if mcpDecode(arguments, &q) != nil || q.Project == "" || q.BaseVersion < 0 {
		return nil, refusal(pa.Invalid, "charter_arguments")
	}
	p, err := charter.ProposeCharterEdit(ctx, q)
	if err != nil {
		return nil, err
	}
	return map[string]any{"proposal_id": p.ID, "base_version": p.BaseVersion, "state": "waiting_for_person"}, nil
}

// charterWorkflowTool records the lead's workflow proposal; it changes
// nothing until the person applies it. A refusal names the rule and the
// state or transition that broke it.
func (s *ownedMCPServer) charterWorkflowTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	charter, ok := s.tools.(app.CharterWorkflowTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "charter_tools")
	}
	if err := charter.CharterProposalAvailable(ctx); err != nil {
		return nil, err
	}
	var q app.CharterWorkflowProposal
	if mcpDecode(arguments, &q) != nil || q.Project == "" || q.BaseVersion < 0 {
		return nil, refusal(pa.Invalid, "charter_arguments")
	}
	p, err := charter.ProposeCharterWorkflow(ctx, q)
	if err != nil {
		return nil, err
	}
	return map[string]any{"proposal_id": p.ID, "base_version": p.BaseVersion, "state": "waiting_for_person"}, nil
}

// charterConflictTool records one report; it changes nothing by itself.
func (s *ownedMCPServer) charterConflictTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	tools, ok := s.tools.(app.CharterConflictTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "charter_conflict_tools")
	}
	var q app.CharterConflictReport
	if mcpDecode(arguments, &q) != nil || q.CharterVersion <= 0 {
		return nil, refusal(pa.Invalid, "charter_conflict_arguments")
	}
	c, err := tools.ReportCharterConflict(ctx, q)
	if err != nil {
		return nil, err
	}
	return map[string]any{"report_id": c.ID, "charter_version": c.Version, "state": "waiting_for_person"}, nil
}

// mcpCharterConflictTool is offered in every turn of a Bot whose Project has
// a team charter.
func mcpCharterConflictTool() map[string]any {
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	return map[string]any{
		"name":        "report_charter_conflict",
		"description": "Report one sentence of yours that the team charter of your Project contradicts, after you compare a new charter version with the charter playbooks assigned to you, your memory, your instructions and any workspace file your instructions tell you to follow. Call it once for each disagreement. charter_version is the version you compared; source is memory, instructions, workspace_file or playbook; give path (relative to your workspace) for a file, the playbook id as path for a charter playbook, and memory_entry_id when it is a memory entry; bot_sentence and charter_sentence are exact quotes; section is the charter heading; suggested_replacement is your sentence rewritten to agree with the charter, or empty to remove it. Change nothing yourself: the person decides on the charter page.",
		"inputSchema": map[string]any{"type": "object", "additionalProperties": false,
			"required": []string{"charter_version", "source", "bot_sentence", "charter_sentence", "section"},
			"properties": map[string]any{
				"charter_version":       map[string]any{"type": "integer", "minimum": 1},
				"source":                map[string]any{"type": "string", "enum": []string{"memory", "instructions", "workspace_file", "playbook"}},
				"path":                  text("Workspace-relative file path for workspace_file; the playbook id for playbook."),
				"memory_entry_id":       text("The memory entry id, for memory only, when you know it."),
				"bot_sentence":          text("Your exact sentence."),
				"charter_sentence":      text("The charter's exact sentence."),
				"section":               text("The charter section heading."),
				"suggested_replacement": text("Your sentence rewritten to agree with the charter; empty to remove it."),
			},
		},
	}
}

// mcpCharterTool is offered to the lead Bot in a direct turn from the person,
// including a change request sent from a charter page.
func mcpCharterTool() map[string]any {
	return map[string]any{
		"name":        "propose_charter_edit",
		"description": "Propose a full Markdown charter for this Project ID and charter base_version (0 if absent). Summarize what you removed and added. The proposal needs Apply on the charter page and goes stale after a new version.",
		"inputSchema": map[string]any{"type": "object", "additionalProperties": false,
			"required": []string{"project", "base_version", "new_text", "summary"},
			"properties": map[string]any{
				"project":      map[string]any{"type": "string", "minLength": 1},
				"base_version": map[string]any{"type": "integer", "minimum": 0},
				"new_text":     map[string]any{"type": "string"},
				"summary":      map[string]any{"type": "string"},
			},
		},
	}
}

// mcpCharterWorkflowTool is offered beside propose_charter_edit.
func mcpCharterWorkflowTool() map[string]any {
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	state := map[string]any{"type": "object", "additionalProperties": false, "required": []string{"id", "title", "bot_id", "kind", "note"},
		"properties": map[string]any{
			"id":     map[string]any{"type": "string", "pattern": "^[a-z0-9-]+$", "maxLength": pa.MaxCharterWorkflowIDBytes},
			"title":  text("The step, one line."),
			"bot_id": text("The Bot of this Project that does it; empty for any Bot."),
			"kind":   map[string]any{"type": "string", "enum": []string{"start", "step", "done"}},
			"note":   text("Optional detail; empty for none."),
		}}
	transition := map[string]any{"type": "object", "additionalProperties": false, "required": []string{"from", "to", "label", "kind"},
		"properties": map[string]any{
			"from":  text("A state id."),
			"to":    text("A state id."),
			"label": text("The outcome that takes this way, e.g. passed or failed; empty for the only way on."),
			"kind":  map[string]any{"type": "string", "enum": []string{"normal", "pass", "return"}},
		}}
	return map[string]any{
		"name":        "propose_charter_workflow",
		"description": "Propose a complete workflow for this Project ID and charter base_version (0 if absent), with a one-line summary. Exactly one start, at least one done, every state reachable, and no transition from done. Refusals name the invalid state or transition. The proposal needs Apply on the charter page and goes stale after a new version.",
		"inputSchema": map[string]any{"type": "object", "additionalProperties": false,
			"required": []string{"project", "base_version", "workflow", "summary"},
			"properties": map[string]any{
				"project":      map[string]any{"type": "string", "minLength": 1},
				"base_version": map[string]any{"type": "integer", "minimum": 0},
				"workflow": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"states", "transitions"},
					"properties": map[string]any{
						"states":      map[string]any{"type": "array", "maxItems": pa.MaxCharterWorkflowStates, "items": state},
						"transitions": map[string]any{"type": "array", "maxItems": pa.MaxCharterWorkflowTransitions, "items": transition},
					},
				},
				"summary": map[string]any{"type": "string"},
			},
		},
	}
}

func mcpLeadBotTool() map[string]any {
	return map[string]any{
		"name": "manage_bots",
		"description": "Manage this computer's Bots for the user. GET with path empty lists Bots (roster): each item's unread_count, has_activity and read_cursor reflect this Lead Bot's own reader perspective (unread_perspective: 'lead_bot', never marked read); check user_unread_count, user_has_activity and user_read_cursor (present when the active turn's user reader is verified) to know what the user has read. An item’s bot.engine_limit, when present, reports engine_quota_exhausted or engine_rate_limited, the agent and reset_at when the engine supplied a reset time. A successful turn on that engine clears it. GET /BOT_ID returns bot and conversation. " +
			"PATCH /BOT_ID with settings.expected_version edits settings (name, instructions, appearance, agent, notify, runtime, permissions or roster). " +
			"For a fresh model session in the same chat, PATCH {settings:{expected_version,roster:{fresh_context:true}}}. " +
			"To compact an idle Bot, POST /BOT_ID/messages with {compact:true,fence:{key,project,conversation_id,binding_id,generation}} from its GET. " +
			"GET /BOT_ID/memory-view lists memory. POST /BOT_ID/memory with {expected_revision,entry:{id,text,kind?,title?,summary?}} adds or replaces an entry. " +
			"POST /BOT_ID/memory/forget with {expected_revision,source_ids} forgets the selected sources. Read the revision first. " +
			"GET /BOT_ID/routines returns schedules and fence. POST there with {fence,id,expected_revision,name,instruction,triggers,enabled,timeout_seconds}; use id empty and revision 0 to create. Daily schedules use {type:'cron',expression,timeZone}. " +
			"POST with path empty creates from settings and optional folder. Other paths include /BOT_ID/visibility, /delete and /stop. " +
			"Every write needs a stable idempotency_key. For Bot messages use message_bot.",
		"inputSchema": map[string]any{"type": "object", "additionalProperties": false,
			"required": []string{"method", "path"},
			"properties": map[string]any{
				"method":          map[string]any{"type": "string", "enum": []string{"GET", "POST", "PATCH", "DELETE"}},
				"path":            map[string]any{"type": "string", "description": "Path within the Bots API, without /v1/project-assistants. Empty for the roster."},
				"query":           map[string]any{"type": "object", "additionalProperties": map[string]string{"type": "string"}},
				"body":            map[string]any{"type": "object", "description": "Bot operation fields. The Host supplies the command and source machine. Use the version or fence from the latest read."},
				"idempotency_key": map[string]any{"type": "string"},
			},
		},
	}
}

func (s *ownedMCPServer) manageBotsTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	lead, ok := s.tools.(app.LeadBotTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "lead_bot_tools")
	}
	var q app.LeadBotRequest
	if mcpDecode(arguments, &q) != nil || (q.Method != "GET" && q.Method != "POST" && q.Method != "PATCH" && q.Method != "DELETE") {
		return nil, refusal(pa.Invalid, "bot_control_arguments")
	}
	return lead.ManageBots(ctx, q)
}

func mcpTeamTools() []any {
	text := func() any { return map[string]any{"type": "string"} }
	tool := func(name, description string, properties map[string]any, required []string) any {
		return map[string]any{"name": name, "description": description, "inputSchema": map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}}
	}
	fields := func() map[string]any {
		return map[string]any{"idempotency_key": map[string]any{"type": "string", "minLength": 1}, "name": text(), "instructions": text(), "avatarColor": text(), "avatarShape": text(), "hidden": map[string]any{"type": "boolean"}}
	}
	create, update := fields(), fields()
	create["folder"] = map[string]any{"type": "string", "description": "Destination Project for the new Bot. Use an exact, unique registered folder name or absolute path on this computer. Omit to use the current Project."}
	update["botId"] = map[string]any{"type": "string", "minLength": 1}
	return []any{
		tool("list_team", "List existing Bot settings, including hidden Bots, with optional case-insensitive query by name. The designated Lead can see all Projects on this computer. Other managers can see their current Project. Match the Project and instructions when names repeat, then use the returned id as botId in update_bot.", map[string]any{"query": text()}, []string{}),
		tool("create_bot", "Propose a new Bot. Set folder to the destination when the person specifies a Project, including another registered Project on this computer. Omit folder to use your current Project. The new Bot inherits your agent, approval policy, mode and explicit team management grant. The person has 270 seconds to approve the complete card, which must fit 2000 UTF-16 units. Reuse idempotency_key after an uncertain response.", create, []string{"idempotency_key", "name"}),
		tool("update_bot", "Use botId from list_team to propose changes to a Bot's name, instructions, appearance or visibility. The designated Lead can update Bots in any Project on this computer. Other managers can update Bots in their current Project. Waits for the person's approval. Reuse idempotency_key after an uncertain response.", update, []string{"idempotency_key", "botId"}),
	}
}

func (s *ownedMCPServer) teamTool(ctx context.Context, name string, arguments json.RawMessage) (any, error) {
	team, ok := s.tools.(app.TeamTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "manage_team")
	}
	if err := team.TeamAvailable(ctx); err != nil {
		return nil, err
	}
	return team.Team(ctx, name, mcpEmpty(arguments))
}

var devServerActionMap = map[string]string{
	"start_dev_server": "start",
	"list_dev_servers": "list",
	"stop_dev_server":  "stop",
	"dev_server_logs":  "logs",
}

func (s *ownedMCPServer) devServerTool(ctx context.Context, name string, arguments json.RawMessage) (any, error) {
	tools, ok := s.tools.(app.DevServerTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "server_tools")
	}
	if err := tools.DevServersAvailable(ctx); err != nil {
		return nil, err
	}
	var q app.DevServerRequest
	if mcpDecode(mcpEmpty(arguments), &q) != nil {
		return nil, refusal(pa.Invalid, "server_arguments")
	}
	q.Action = devServerActionMap[name]
	return tools.DevServers(ctx, q)
}

func (s *ownedMCPServer) reactTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	tools, ok := s.tools.(app.ReactionTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "reactions")
	}
	var q struct {
		Emoji string `json:"emoji"`
		To    string `json:"to,omitempty"`
	}
	if mcpDecode(arguments, &q) != nil {
		return nil, refusal(pa.Invalid, "reaction_arguments")
	}
	return tools.React(ctx, q.Emoji, q.To)
}

func (s *ownedMCPServer) networkBotTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	tools, ok := s.tools.(app.NetworkTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "network_tools")
	}
	var q app.NetworkToolRequest
	if mcpDecode(arguments, &q) != nil {
		return nil, refusal(pa.Invalid, "network_arguments")
	}
	return tools.NetworkBot(ctx, q)
}

func (s *ownedMCPServer) listBotsTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	tools, ok := s.tools.(app.CollaborationTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "collaboration_tools")
	}
	var q pa.BotDirectoryQuery
	if mcpDecode(mcpEmpty(arguments), &q) != nil {
		return nil, refusal(pa.Invalid, "bot_directory_arguments")
	}
	return tools.ListBots(ctx, q)
}
