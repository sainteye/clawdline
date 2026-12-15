package orchestrator

import (
	"context"
	"errors"
	"testing"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func codingToCodex(c *botsvc.AssistantCurrent) {
	c.Assistant = "claude"
	c.DispatchAgents = []pa.DispatchAgentOption{{Agent: pa.ClaudeCode, Efforts: []string{}}, {Agent: pa.Codex, Efforts: []string{"high", "xhigh"}}}
	c.SharedSettings = pa.SharedSettings{Rules: []pa.DispatchRule{{ID: "code", Kind: "coding", Agents: []pa.DispatchRuleAgent{{Agent: pa.Codex, Effort: "xhigh"}}, Scope: pa.SharedScope{All: true}}}}
}

func TestBotDispatchRuleStartsTheRulesAgentWithItsEffort(t *testing.T) {
	b, ctx, c, q, _ := assistantBrokerFixture(t)
	codingToCodex(c)
	q.Choice = pa.DispatchChoice{Kind: "coding"}
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if out.Record.Assistant != "codex" || out.Record.ReasoningEffort != "xhigh" {
		t.Fatalf("rule dispatch = %s/%s, want codex/xhigh", out.Record.Assistant, out.Record.ReasoningEffort)
	}
}

func useClaudeDispatchTerminal(t *testing.T, b *Broker) {
	t.Helper()
	b.Host.Live = func(context.Context) []session.Session {
		return []session.Session{{ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantClaude}}
	}
	termIO(b).OnScreen = func(_ context.Context, id string) (string, bool) {
		return screen(t, "claude-composer"), id == "%80"
	}
}

func TestBotDispatchWithoutRulesStaysOnClaude(t *testing.T) {
	b, ctx, c, q, _ := assistantBrokerFixture(t)
	c.Assistant = "claude"
	useClaudeDispatchTerminal(t, b)
	q.Choice = pa.DispatchChoice{Kind: "coding"}
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil || out.Record.Assistant != "claude" || out.Record.ReasoningEffort != "" {
		t.Fatalf("no-rule dispatch = %s %s (%s), %v", out.Record.Assistant, out.Record.State, out.Record.Verdict, err)
	}
}

func TestBotDispatchExplicitAgentBeatsTheRuleAndBadValuesAreRefused(t *testing.T) {
	b, ctx, c, q, _ := assistantBrokerFixture(t)
	codingToCodex(c)
	q.Choice = pa.DispatchChoice{Kind: "coding", Agent: "antigravity"}
	_, err := b.DispatchAssistant(ctx, q)
	var f *pa.Failure
	if !errors.As(err, &f) || f.Field != "dispatch_agent" || f.Allowed != "claude, codex" {
		t.Fatalf("unavailable agent = %v %+v", err, f)
	}
	useClaudeDispatchTerminal(t, b)
	q.Choice = pa.DispatchChoice{Kind: "coding", Agent: "claude"}
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil || out.Record.Assistant != "claude" {
		t.Fatalf("explicit agent = %s %s (%s), %v", out.Record.Assistant, out.Record.State, out.Record.Verdict, err)
	}
}

// A rule that sends work to Codex launches it with the person's dispatch
// permission. Before, the Bot carried Claude's Auto mode and Codex was refused.
func TestBotDispatchRuleToCodexUsesTheDispatchPermission(t *testing.T) {
	b, ctx, c, q, _ := assistantBrokerFixture(t)
	codingToCodex(c)
	q.Choice = pa.DispatchChoice{Kind: "coding"}
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if out.Record.Assistant != "codex" || out.Record.PermissionMode != "full" {
		t.Fatalf("rule dispatch = %s/%s, want codex/full (the unset dispatch setting)", out.Record.Assistant, out.Record.PermissionMode)
	}
}

// designToClaude is the shape that went wrong: the default is Codex and only
// the design rule names Claude Code.
func designToClaude(c *botsvc.AssistantCurrent) {
	c.Assistant = "claude"
	c.DispatchAgents = []pa.DispatchAgentOption{{Agent: pa.ClaudeCode, Efforts: []string{}}, {Agent: pa.Codex, Efforts: []string{"high", "xhigh"}}}
	c.SharedSettings = pa.SharedSettings{
		Default: &pa.DispatchRuleAgent{Agent: pa.Codex},
		Rules: []pa.DispatchRule{
			{ID: "code", Kind: "寫程式", Hint: "後端", Agents: []pa.DispatchRuleAgent{{Agent: pa.Codex}}, Scope: pa.SharedScope{All: true}},
			{ID: "design", Kind: "設計版面", Hint: "UI/UX", Agents: []pa.DispatchRuleAgent{{Agent: pa.ClaudeCode}, {Agent: pa.Codex}}, Scope: pa.SharedScope{All: true}},
		},
	}
}

// A Bot's own dispatch_work that names no kind while rules apply is refused
// with the kinds to choose from, instead of silently running the default.
func TestBotDispatchWithRulesMustNameAKind(t *testing.T) {
	b, ctx, c, q, _ := assistantBrokerFixture(t)
	designToClaude(c)
	q.RequireKind = true
	_, err := b.DispatchAssistant(ctx, q)
	var f *pa.Failure
	if !errors.As(err, &f) || f.Field != "dispatch_kind" || f.Allowed != "寫程式 (後端); 設計版面 (UI/UX); none (no kind fits; runs the default agent)" {
		t.Fatalf("missing kind = %v %+v", err, f)
	}
	q.Choice = pa.DispatchChoice{Kind: "design"}
	if _, err = b.DispatchAssistant(ctx, q); !errors.As(err, &f) || f.Field != "dispatch_kind" {
		t.Fatalf("unlisted kind = %v", err)
	}
	useClaudeDispatchTerminal(t, b)
	q.Choice = pa.DispatchChoice{Kind: "設計版面"}
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil || out.Record.Assistant != "claude" {
		t.Fatalf("design kind = %s %s (%s), %v", out.Record.Assistant, out.Record.State, out.Record.Verdict, err)
	}
}

func TestBotDispatchKindNoneRunsTheDefault(t *testing.T) {
	b, ctx, c, q, _ := assistantBrokerFixture(t)
	designToClaude(c)
	q.RequireKind = true
	q.Choice = pa.DispatchChoice{Kind: "none"}
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil || out.Record.Assistant != "codex" {
		t.Fatalf("kind none = %v, %v", out.Record.Assistant, err)
	}
}

// A brief relayed from a Bot's agent through the CLI has no kind to give, so
// it keeps running on the default as before.
func TestBotDispatchWithoutKindRequirementKeepsTheDefault(t *testing.T) {
	b, ctx, c, q, _ := assistantBrokerFixture(t)
	designToClaude(c)
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil || out.Record.Assistant != "codex" {
		t.Fatalf("relayed dispatch = %v, %v", out.Record.Assistant, err)
	}
}
