package projectassistantacp

import (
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
}
