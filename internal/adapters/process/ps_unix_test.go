//go:build darwin || linux

package process

import (
	"context"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/session"
)

// One Codex terminal carries four processes, and only one of them is holding
// the conversation open. The npm package's `codex` is a script run by node, so
// the executable on its line is `node` and it is not an assistant at all —
// which is the only reason the pid asked about is the platform binary.
//
// It matters because the wrapper holds no rollout open: measured on this Mac
// on 2026-09-20, across four Codex sessions the wrapper held none and the
// binary held every one, so asking the wrapper would answer `no_record` for
// every session on the machine — the one wrong answer that looks exactly like
// the right one.
func TestOnlyTheProcessHoldingTheConversationIsTheSession(t *testing.T) {
	binary := "/Users/x/.nvm/versions/node/v24.1.0/lib/node_modules/@openai/codex/node_modules/@openai/codex-darwin-arm64/vendor/aarch64-apple-darwin/bin/codex"
	if got := classify(binary); got != session.AssistantCodex {
		t.Fatalf("the platform binary is the session, got %q", got)
	}
	if got := classify(binary + " resume c0de0001-0000-4000-8000-000000000001"); got != session.AssistantCodex {
		t.Fatalf("a resumed session is still one, got %q", got)
	}
	for _, command := range []string{
		"node /Users/x/.nvm/versions/node/v24.1.0/bin/codex",
		binary + "-code-mode-host",
		"/Applications/ChatGPT.app/Contents/Resources/cua_node/bin/node /Users/x/.codex/plugins/cache/openai-bundled/unified-computer-use/scripts/launch.mjs",
	} {
		if got := classify(command); got != "" {
			t.Fatalf("%q was taken for a %q session", command, got)
		}
	}
}

func TestClassifyCommandDetectsNonInteractiveCLIMode(t *testing.T) {
	cases := []struct {
		command   string
		assistant session.Assistant
		mode      session.ExecutionMode
	}{
		{"/synthetic/bin/codex", session.AssistantCodex, ""},
		{"/synthetic/bin/codex resume c0de0001-0000-4000-8000-000000000001", session.AssistantCodex, ""},
		{"/synthetic/bin/codex review --uncommitted", session.AssistantCodex, session.ExecutionCodexReview},
		{"/synthetic/bin/codex -c model_reasoning_effort=high --model o3 review --base main", session.AssistantCodex, session.ExecutionCodexReview},
		{"/synthetic/bin/codex exec inspect repo", session.AssistantCodex, session.ExecutionCodexExec},
		{"/synthetic/bin/codex --full-auto e inspect repo", session.AssistantCodex, session.ExecutionCodexExec},
		{"/synthetic/bin/claude", session.AssistantClaude, ""},
		{"/synthetic/bin/claude --resume c0de0001-0000-4000-8000-000000000001", session.AssistantClaude, ""},
		{"/synthetic/bin/claude -p review diff", session.AssistantClaude, session.ExecutionClaudePrint},
		{"/synthetic/bin/claude --model opus --print review diff", session.AssistantClaude, session.ExecutionClaudePrint},
		{"/synthetic/bin/claude -- -p literal", session.AssistantClaude, ""},
	}
	for _, tc := range cases {
		assistant, mode := classifyCommand(tc.command)
		if assistant != tc.assistant || mode != tc.mode {
			t.Fatalf("classifyCommand(%q) = (%q, %q), want (%q, %q)", tc.command, assistant, mode, tc.assistant, tc.mode)
		}
	}
}

func TestScanMarksNonInteractiveCLIProcessWorking(t *testing.T) {
	ps := &PS{
		table: func(context.Context) ([]byte, error) {
			return []byte(
				"ttys014 40100 40100 40100 40001 /synthetic/bin/codex review --uncommitted\n" +
					"ttys015 40101 40101 40101 40001 /synthetic/bin/codex\n" +
					"ttys016 40102 40102 40102 40001 /synthetic/bin/claude -p check\n",
			), nil
		},
	}
	inv, err := ps.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.Sessions) != 3 {
		t.Fatalf("got %d sessions, want 3: %+v", len(inv.Sessions), inv.Sessions)
	}
	if inv.Sessions[0].ExecutionMode != session.ExecutionCodexReview || inv.Sessions[0].State != session.StateWorking {
		t.Fatalf("codex review row = %+v", inv.Sessions[0])
	}
	if inv.Sessions[1].ExecutionMode != "" || inv.Sessions[1].State != session.StateUnknown {
		t.Fatalf("interactive codex row = %+v", inv.Sessions[1])
	}
	if inv.Sessions[2].ExecutionMode != session.ExecutionClaudePrint || inv.Sessions[2].State != session.StateWorking {
		t.Fatalf("claude -p row = %+v", inv.Sessions[2])
	}
}
