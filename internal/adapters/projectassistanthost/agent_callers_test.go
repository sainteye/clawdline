package projectassistanthost

import (
	"context"
	"fmt"
	"strings"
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
	q := app.OpenRequest{Bot: pa.Bot{Key: pa.BotKey{MachineID: "m", BotID: "scout"}, Name: "Scout", Agent: pa.ClaudeCode},
		Binding: pa.ExecutionBinding{Agent: pa.Codex}, Directory: "/repo"}
	h.registerAgent(id, q, NativeWork{}, life)

	got, ok := h.AgentCaller(id)
	if !ok || got.Name != "Scout" || got.Key.BotID != "scout" || got.Assistant != "codex" || got.Directory != "/repo" || got.Outputs == nil {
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

// `clawdline dispatch` from the agent is the turn's own dispatch_work, in
// the Bot's own Project, never a second door.
func TestAgentCallerDispatchesThroughTheTurnsDispatchWork(t *testing.T) {
	h := &Host{}
	const id = "20000000-0000-4000-8000-000000000001"
	var got []string
	tools := NativeWork{dispatchHook: func(_ context.Context, key, title, brief string, claims []string, project, persona, board string, cont bool) (pa.WorkLink, error) {
		got = append(got, key, title, brief, strings.Join(claims, ","), project, persona, board, fmt.Sprint(cont))
		return pa.WorkLink{TaskID: "task"}, nil
	}}
	h.registerAgent(id, app.OpenRequest{Bot: pa.Bot{Key: pa.BotKey{MachineID: "m", BotID: "scout"}, Agent: pa.Codex}}, tools, &workLifetime{})
	bot, ok := h.AgentCaller(id)
	if !ok {
		t.Fatal("no caller")
	}
	link, err := bot.Dispatch(t.Context(), "cli-task", "Title", "Brief", []string{"a.go"}, "reviewer")
	if err != nil || link.TaskID != "task" || strings.Join(got, "|") != "cli-task|Title|Brief|a.go||reviewer||false" {
		t.Fatalf("dispatch_work asked %q: %+v %v", got, link, err)
	}
}
