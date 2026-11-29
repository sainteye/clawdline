package projectassistanthost

import (
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// A Bot's agent is a caller exactly while its turn's work lifetime is open:
// the CLI it runs is attributed to the Bot, and a finished turn is not.
func TestAgentCallerLivesAsLongAsTheTurn(t *testing.T) {
	h := &Host{}
	const id = "20000000-0000-4000-8000-000000000001"
	life := &workLifetime{}
	q := app.OpenRequest{Bot: pa.Bot{Key: pa.BotKey{MachineID: "m", BotID: "atlas"}, Name: "Atlas", Agent: pa.ClaudeCode},
		Binding: pa.ExecutionBinding{Agent: pa.Codex}, Directory: "/repo"}
	h.registerAgent(id, q, NativeWork{}, life)

	got, ok := h.AgentCaller(id)
	if !ok || got.Name != "Atlas" || got.Key.BotID != "atlas" || got.Assistant != "codex" || got.Directory != "/repo" || got.Outputs == nil {
		t.Fatalf("running agent: %+v %v", got, ok)
	}
	if _, ok := h.AgentCaller("20000000-0000-4000-8000-000000000099"); ok {
		t.Fatal("an unknown conversation resolved to a Bot")
	}
	life.invalidate()
	if _, ok := h.AgentCaller(id); ok {
		t.Fatal("a finished turn is still a caller")
	}
	if len(h.agents.entries) != 0 {
		t.Fatalf("a closed entry was kept: %d", len(h.agents.entries))
	}
	var nilHost *Host
	if _, ok := nilHost.AgentCaller(id); ok {
		t.Fatal("no host resolved a Bot")
	}
}
