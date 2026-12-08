package mcp

import (
	"encoding/json"
	"testing"
	"unicode"
)

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// MCP tool schemas are English-only so every turn does not pay twice in tokens
// for duplicated translations.
func TestMCPDescriptionsAvoidBilingualDuplication(t *testing.T) {
	var allTools []any
	allTools = append(allTools, Tools()...)
	allTools = append(allTools, mcpDevServerTools()...)
	allTools = append(allTools, mcpBackgroundTool(), mcpDiscoveryTool(false), mcpDiscoveryTool(true))
	allTools = append(allTools, mcpTeamTools()...)
	allTools = append(allTools, mcpLeadBotTool(), mcpLeadCharterTool())
	allTools = append(allTools, mcpCharterTool(), mcpCharterWorkflowTool(), mcpCharterConflictTool())
	allTools = append(allTools, mcpPlaybookTools()...)

	raw, err := json.Marshal(allTools)
	if err != nil {
		t.Fatal(err)
	}
	if containsHan(string(raw)) {
		t.Fatalf("MCP tool definitions contain Han characters (bilingual duplication)")
	}
	// No cap on the catalog's total: a fixed total set at today's size made
	// every useful sentence in any tool a red build (decided 2026-11-29).
	// One schema is capped only to catch a runaway description.
	for _, tool := range allTools {
		one, err := json.Marshal(tool)
		if err != nil {
			t.Fatal(err)
		}
		if len(one) > 8000 {
			name, _ := tool.(map[string]any)["name"].(string)
			t.Errorf("MCP tool %s schema is %d bytes, over 8000", name, len(one))
		}
	}
}
