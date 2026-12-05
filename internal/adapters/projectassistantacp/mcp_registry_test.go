package projectassistantacp

import (
	"context"
	"encoding/json"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestMCPToolRegistryCoversEveryListedToolWithoutDuplicates(t *testing.T) {
	t.Parallel()
	index := buildMCPToolIndex(mcpToolRegistry)
	if len(index) == 0 {
		t.Fatal("expected registered MCP tools")
	}

	var catalog []any
	catalog = append(catalog, mcpTools()...)
	catalog = append(catalog, mcpDevServerTools()...)
	catalog = append(catalog, mcpBackgroundTool())
	catalog = append(catalog, mcpTeamTools()...)
	catalog = append(catalog, mcpLeadBotTool())
	catalog = append(catalog, mcpCharterTool(), mcpCharterWorkflowTool(), mcpCharterConflictTool())

	seen := map[string]bool{}
	for _, item := range catalog {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := entry["name"].(string)
		if name == "" {
			t.Fatalf("listed tool without name: %+v", entry)
		}
		if seen[name] {
			t.Fatalf("duplicate listed MCP tool %q", name)
		}
		seen[name] = true
		if hostBound(name) {
			continue
		}
		if _, registered := index[name]; !registered {
			t.Errorf("listed MCP tool %q is missing from mcpToolRegistry", name)
		}
	}
}

func TestMCPToolRegistryRejectsUnknownTool(t *testing.T) {
	t.Parallel()
	server := &ownedMCPServer{}
	_, err := server.callTool(context.Background(), "nonexistent_tool_name", json.RawMessage(`{}`))
	if pa.Code(err) != pa.Unsupported {
		t.Fatalf("got code %q, want %q (err=%v)", pa.Code(err), pa.Unsupported, err)
	}
}
