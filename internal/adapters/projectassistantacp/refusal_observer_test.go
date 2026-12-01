package projectassistantacp

import (
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestLogToolRefusalNormalizesUnknownToolTarget(t *testing.T) {
	type recorded struct {
		botID, tool, code, field string
	}
	var got []recorded
	unregister := RegisterToolRefusalObserver(func(botID, tool, code, field string) {
		got = append(got, recorded{botID: botID, tool: tool, code: code, field: field})
	})
	defer unregister()

	logToolRefusal("bot-alpha", "secret_prompt_injection_tool", refusal(pa.Invalid, "mcp_tool"))
	logToolRefusal("bot-alpha", "message_work", refusal(pa.ScopeDenied, "work_owner"))

	if len(got) != 2 {
		t.Fatalf("expected 2 observed refusals, got %d", len(got))
	}
	if got[0].tool != "(unknown_tool)" || got[0].code != string(pa.Invalid) || got[0].field != "mcp_tool" {
		t.Fatalf("expected unknown tool normalized to (unknown_tool), got %+v", got[0])
	}
	if got[1].tool != "message_work" || got[1].code != string(pa.ScopeDenied) || got[1].field != "work_owner" {
		t.Fatalf("expected known tool preserved, got %+v", got[1])
	}
}
