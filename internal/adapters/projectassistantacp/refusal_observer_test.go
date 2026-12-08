package projectassistantacp

import (
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestToolRefusalObserverReceivesAndUnregisters(t *testing.T) {
	type recorded struct {
		botID, tool, code, field string
	}
	var got []recorded
	unregister := RegisterToolRefusalObserver(func(botID, tool, code, field string) {
		got = append(got, recorded{botID: botID, tool: tool, code: code, field: field})
	})

	notifyToolRefusalObservers("bot-alpha", "message_work", string(pa.ScopeDenied), "work_owner")
	unregister()
	notifyToolRefusalObservers("bot-alpha", "message_work", string(pa.ScopeDenied), "after_unregister")

	if len(got) != 1 {
		t.Fatalf("expected 1 observed refusal before unregister, got %d", len(got))
	}
	if got[0].botID != "bot-alpha" || got[0].tool != "message_work" || got[0].code != string(pa.ScopeDenied) || got[0].field != "work_owner" {
		t.Fatalf("unexpected refusal metadata: %+v", got[0])
	}
}
