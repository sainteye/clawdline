package orchestrator

import (
	"strings"

	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
)

func TestAChildUsesTheMachinesDefaultModelUnlessItsBriefOverridesIt(t *testing.T) {
	b, _ := newTestBroker(t)
	b.testSettings().OnDefaultReasoningEffort = func(string) string { return "high" }
	b.testSettings().OnDefaultModel = func(assistant string) string {
		if assistant == "codex" {
			return "gpt-6-sol"
		}
		return "claude-opus-5-5"
	}
	r, line := dispatchWith(t, b, "c2800011-0000-4000-8000-000000000011", "codex", nil)
	if r.Model != "gpt-6-sol" || r.ReasoningEffort != "high" || !strings.Contains(line, " codex --model gpt-6-sol --config model_reasoning_effort=high") {
		t.Fatalf("machine default: record=%q line=%s", r.Model, line)
	}

	b, _ = newTestBroker(t)
	b.testSettings().OnDefaultModel = func(string) string { return "gpt-6-sol" }
	b.testSettings().OnDefaultReasoningEffort = func(string) string { return "high" }
	r, line = dispatchWith(t, b, "c2800012-0000-4000-8000-000000000012", "codex",
		map[string]any{"model": "gpt-5.6-luna", "reasoning_effort": "xhigh"})
	if r.Model != "gpt-5.6-luna" || !strings.Contains(line, "--model gpt-5.6-luna") || strings.Contains(line, "gpt-6-sol") || r.ReasoningEffort != "xhigh" || !strings.Contains(line, "model_reasoning_effort=xhigh") {
		t.Fatalf("brief override: record=%q line=%s", r.Model, line)
	}
}

func TestABrokerOpenedSessionUsesTheMachinesDefaultModel(t *testing.T) {
	b, ctx := newTestBroker(t)
	b.testSettings().OnDefaultModel = func(assistant string) string {
		if assistant == "claude" {
			return "claude-opus-5-5"
		}
		return "gpt-6-sol"
	}
	launcher := &recordingLauncher{pane: "%93"}
	b.Host.Launcher = launcher
	if _, err := b.Coordination.OpenSession(ctx, t.TempDir(), "clawdline-root-default-model", "claude", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(launcher.line(), " claude --model claude-opus-5-5") {
		t.Fatalf("machine default: %s", launcher.line())
	}
	if _, err := b.Coordination.OpenSession(ctx, t.TempDir(), "clawdline-root-explicit-model", "claude", "sonnet", "", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(launcher.line(), " claude --model sonnet") || strings.Contains(launcher.line(), "claude-opus-5-5") {
		t.Fatalf("explicit override: %s", launcher.line())
	}
}

func TestANativeChildSelectsItsOwnDefaultBeforeFailingClosedWithoutContext(t *testing.T) {
	for _, explicit := range []string{"", "max"} {
		b, ctx := newTestBroker(t)
		reads := 0
		b.testSettings().OnDefaultReasoningEffort = func(assistant string) string {
			reads++
			if assistant != projects.AssistantAntigravity {
				t.Errorf("wrong provider %q", assistant)
			}
			return "medium"
		}
		completed := false
		got := b.Dispatch.Spawn(ctx, brokerstate.Record{Assistant: projects.AssistantAntigravity, RecordLaunchOptions: brokerstate.RecordLaunchOptions{ReasoningEffort: explicit}}, t.TempDir(), "synthetic", func() { completed = true })
		want := explicit
		wantReads := 0
		if explicit == "" {
			want = "medium"
			wantReads = 1
		}
		if got.ReasoningEffort != want || reads != wantReads || got.State != model.StateSpawnFailed || !completed {
			t.Fatalf("explicit=%q effort=%q reads=%d state=%s completion=%v", explicit, got.ReasoningEffort, reads, got.State, completed)
		}
	}
}
