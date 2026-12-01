//go:build darwin || linux

package orchestrator

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// `clawdline callback` from a Bot's agent answered root_unresolved: its
// notice is typed into a terminal the agent does not have. The callback now
// belongs to the Bot and its end wakes the Bot's chat.
func TestABotAgentCallbackWakesTheBot(t *testing.T) {
	b, ctx, current, _, completed := botAgentFixture(t)
	id := "c0000000-0000-4000-8000-0000000000b1"
	req := callbackRequest(t, id, "sh", "-c", "while [ ! -f release ]; do sleep 0.05; done")
	req.Root = RootRef{SessionID: botConversation, Assistant: "codex"}
	out, err := b.StartCallback(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	o := out.Record.AssistantOwner
	if o == nil || o.Fence != current.Fence || o.TurnID != current.ActiveTurnID || !o.ContinueOnCompletion ||
		out.Record.Root != nil || out.Record.RootTerminalID != "" {
		t.Fatalf("not the Bot's callback: %+v owner %+v", out.Record, o)
	}
	current.ActiveTurnID = ""
	if err := os.WriteFile(filepath.Join(req.Dir, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	r := settledWithin(t, b, ctx, id, 10*time.Second)
	if r.State != StateSuccess || r.Notice != nil {
		t.Fatalf("settled %s with notice %+v", r.State, r.Notice)
	}
	if len(*completed) != 1 || (*completed)[0].Link.TaskID != id || (*completed)[0].Link.Title != req.Title {
		t.Fatalf("the Bot was not woken: %+v", *completed)
	}
}

func TestABotAgentWhoseTurnEndedOrAnUnknownConversationCannotStartACallback(t *testing.T) {
	b, ctx, current, _, _ := botAgentFixture(t)
	req := callbackRequest(t, "c0000000-0000-4000-8000-0000000000b2", "true")
	req.Root = RootRef{SessionID: "20000000-0000-4000-8000-000000000099", Assistant: "codex"}
	if _, err := b.StartCallback(ctx, req); refusalCode(err) != "root_unresolved" {
		t.Fatalf("unknown conversation answered %v", err)
	}
	current.ActiveTurnID = ""
	req.Root.SessionID = botConversation
	if _, err := b.StartCallback(ctx, req); refusalCode(err) != "bot_turn_ended" {
		t.Fatalf("ended turn answered %v", err)
	}
	rows, _, _ := b.Records(ctx)
	if len(rows) != 0 {
		t.Fatalf("a refusal made %d task(s)", len(rows))
	}
}
