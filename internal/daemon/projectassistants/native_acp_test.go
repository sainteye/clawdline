package projectassistants

import (
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/config"
)

func TestBotModuleRegistersNativeToolRefusals(t *testing.T) {
	bots := New(config.Config{Dir: t.TempDir()})
	var gotBot, gotTool, gotCode, gotField string
	unregister := bots.RegisterToolRefusalObserver(func(botID, tool, code, field string) {
		gotBot, gotTool, gotCode, gotField = botID, tool, code, field
	})
	defer unregister()
	projectassistantacp.NotifyToolRefusalForTest("bot-acp", "read_file", "pa_scope_denied", "scope")
	if gotBot != "bot-acp" || gotTool != "read_file" || gotCode != "pa_scope_denied" || gotField != "scope" {
		t.Fatalf("tool refusal observer mismatch: got (%q,%q,%q,%q)", gotBot, gotTool, gotCode, gotField)
	}
}
