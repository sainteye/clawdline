package projectassistantacp

import (
	"encoding/json"
	"testing"
	"unicode"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// Model-only Bot frames and MCP tool schemas are English-only so every turn
// does not pay twice in tokens for duplicated translations.
func TestBotSystemPromptAndMCPDescriptionsAvoidBilingualDuplication(t *testing.T) {
	regular := systemPrompt(app.OpenRequest{
		Bot:       pa.Bot{Name: "Synthetic", Agent: pa.ClaudeCode},
		Directory: "/workspace/demo",
	})
	if containsHan(regular) {
		t.Fatalf("systemPrompt contains Han characters (bilingual duplication): %s", regular)
	}
	if len(regular) > 7600 {
		t.Fatalf("regular systemPrompt grew past budget: %d chars", len(regular))
	}

	lead := systemPrompt(app.OpenRequest{
		Bot:       pa.Bot{Name: "Lead", Agent: pa.ClaudeCode, Lead: true},
		Directory: "/workspace/demo",
	})
	if containsHan(lead) {
		t.Fatalf("lead systemPrompt contains Han characters (bilingual duplication): %s", lead)
	}
	if len(lead) > 9500 {
		t.Fatalf("lead systemPrompt grew past budget: %d chars", len(lead))
	}

	var allTools []any
	allTools = append(allTools, mcpTools()...)
	allTools = append(allTools, mcpDevServerTools()...)
	allTools = append(allTools, mcpBackgroundTool())
	allTools = append(allTools, mcpTeamTools()...)
	allTools = append(allTools, mcpLeadBotTool(), mcpLeadCharterTool())
	allTools = append(allTools, mcpCharterTool(), mcpCharterWorkflowTool(), mcpCharterConflictTool())
	allTools = append(allTools, mcpPlaybookTools()...)
	allTools = append(allTools, mcpBotRequestTools()...)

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
