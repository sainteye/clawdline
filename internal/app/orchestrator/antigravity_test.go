package orchestrator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestAntigravityRootAndEffortStayExplicit(t *testing.T) {
	for _, name := range []string{"claude", "codex", "antigravity", "agy", ""} {
		body := json.RawMessage(`{"session_id":"synthetic-owner","assistant":"` + name + `"}`)
		root, err := admitRoot(&body)
		if name == "agy" || name == "" {
			if err == nil {
				t.Fatal("unnamed root fallback", name)
			}
		} else if err != nil || root.Assistant != name {
			t.Fatal(root, err)
		}
	}
	for _, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
		got, err := admitReasoningEffort(json.RawMessage(`"`+effort+`"`), "antigravity")
		if err != nil || got != effort {
			t.Fatal(got, err)
		}
	}
	if _, err := admitReasoningEffort(json.RawMessage(`"ultra"`), "antigravity"); err == nil || !strings.Contains(err.Error(), "xhigh, max") || strings.Contains(err.Error(), "ultra") {
		t.Fatal("foreign effort vocabulary", err)
	}
}

func TestAntigravityComposerDoesNotUseClaudeFallback(t *testing.T) {
	frame := strings.Repeat("─", 60)
	idle := "Antigravity CLI 1.4.5\n" + frame + "\n>\n" + frame + "\n? for shortcuts                 Gemini 3.8 Flash · high"
	if !dispatchsvc.ComposerReady(idle, session.AssistantAntigravity) || brokerstate.ReadComposer(idle, session.AssistantAntigravity) != outboxsvc.ComposerEmpty {
		t.Fatal("native idle")
	}
	draft := strings.Replace(idle, "\n>\n", "\n> retained draft\n", 1)
	if dispatchsvc.ComposerReady(draft, session.AssistantAntigravity) || brokerstate.ReadComposer(draft, session.AssistantAntigravity) != outboxsvc.ComposerDraft {
		t.Fatal("draft overwritten")
	}
	if dispatchsvc.ComposerReady(frame+"\n❯\n"+frame, session.AssistantAntigravity) || dispatchsvc.ComposerReady(frame+"\n❯\n"+frame, session.Assistant("foreign")) {
		t.Fatal("Claude fallback")
	}
}
