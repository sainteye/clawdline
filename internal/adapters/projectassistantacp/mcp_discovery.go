package projectassistantacp

import (
	"context"
	"encoding/json"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const (
	discoverProjectTool = "discover_project"
	recordDiscoveryTool = "record_discovery"
)

func (s *ownedMCPServer) discoveryTools() []any {
	tools, ok := s.tools.(app.DiscoveryTools)
	if !ok {
		return nil
	}
	if tools.DiscoveryAvailable(true) {
		return []any{mcpDiscoveryTool(true)}
	}
	if tools.DiscoveryAvailable(false) {
		return []any{mcpDiscoveryTool(false)}
	}
	return nil
}

func mcpDiscoveryTool(worker bool) map[string]any {
	str := map[string]any{"type": "string"}
	strings := map[string]any{"type": "array", "items": str}
	number := map[string]any{"type": "number", "minimum": 0}
	object := func(properties map[string]any) map[string]any {
		return map[string]any{"type": "object", "additionalProperties": false, "properties": properties}
	}
	props := map[string]any{"idempotency_key": str, "offset": map[string]any{"type": "integer", "minimum": 0}}
	name := discoverProjectTool
	description := "Read a registered Project's discovery profile and dont_raise topics, save first-run answers, start an independent discovery round, or stop an owned round. When profile is null, ask once with ask_person and complete suggested replies for website URL, app, docs or history only, and whether login is needed. Save the person's confirmed answers, never credentials. If login is needed, open the site in the main chat's browser and ask the person to take over before starting the round. Use the round card for ongoing progress."
	if worker {
		name = recordDiscoveryTool
		description = "Submit an evidenced finding from this discovery round, report progress, record discarded candidates, or read this Project’s person messages and Board work using history, or read dont_raise topics using rules. Use two same-size screenshots of the same product page before and after a temporary DOM/CSS edit or a fixture styled by the real product. Pass send_file output IDs for both and same_surface=true. If that is unavailable, submit an illustration using publish_artifact or send_file and omit same_surface; it will be labelled and ranked below comparable screenshots. Use a stable topic and reuse the idempotency key on a retry."
		evidence := object(map[string]any{"steps": strings, "seconds": number, "quote": str, "quote_message_id": str})
		props["action"] = map[string]any{"type": "string", "enum": []string{"progress", "submit", "discard", "history", "rules"}}
		props["same_surface"] = map[string]any{"type": "boolean", "description": "Both output IDs are screenshots from the same actual product screen at the same viewport, with only the proposed change applied."}
		props["query"], props["after_work_id"] = str, str
		props["after_work_time"] = props["offset"]
		for _, field := range []string{"looking_at", "title", "description", "acceptance", "before_output_id", "after_output_id", "reason"} {
			props[field] = str
		}
		props["finding"] = object(map[string]any{
			"type":  map[string]any{"type": "string", "enum": []string{"ui", "efficiency", "capability", "clarity", "workflow"}},
			"topic": str, "before": evidence, "after": evidence, "benefit": str, "source": str,
			"source_kind": map[string]any{"type": "string", "enum": []string{"walkthrough", "person", "history", "docs"}},
			"size":        map[string]any{"type": "string", "enum": []string{"small", "medium", "large"}},
		})
	} else {
		props["action"] = map[string]any{"type": "string", "enum": []string{"profile", "rules", "save_profile", "start", "stop"}}
		props["project_id"], props["round_id"], props["focus"] = str, str, str
		props["time_budget"] = map[string]any{"type": "integer", "minimum": 0, "description": "Estimated duration in seconds"}
		props["profile"] = object(map[string]any{
			"surface":  map[string]any{"type": "string", "enum": []string{"url", "app", "docs", "history"}},
			"location": str, "login_required": map[string]any{"type": "boolean"}, "sources": strings,
		})
	}
	schema := object(props)
	schema["required"] = []string{"action"}
	return map[string]any{"name": name, "description": description, "inputSchema": schema}
}

func (s *ownedMCPServer) discoveryTool(ctx context.Context, name string, args json.RawMessage) (any, error) {
	tools, ok := s.tools.(app.DiscoveryTools)
	if !ok || !tools.DiscoveryAvailable(name == recordDiscoveryTool) {
		return nil, refusal(pa.ScopeDenied, "discovery_tool")
	}
	var q app.DiscoveryRequest
	if mcpDecode(args, &q) != nil {
		return nil, refusal(pa.Invalid, "discovery_arguments")
	}
	return tools.Discovery(ctx, q)
}
