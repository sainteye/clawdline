package session

import (
	"fmt"
	"strings"
	"testing"
)

// Claude Code 2.1.335 draws a Bash confirmation prompt with a solid top rule,
// dashed/dotted inner dividers around the command and safety warning, a live
// auto-block countdown, and two blank rows before "Do you want to proceed?".
// Before this fix, two blank rows, the 12-line reach cap, and inner dividers
// treated as outer rules left Question empty, so the console rendered only
// "1. Yes" and "2. No".
func claudeDangerousBashPrompt(divider, countdownLine1, countdownLine2 string) string {
	return strings.Join([]string{
		"──────────────────────────────────────────────────────────────────────────",
		" Bash command",
		" Run shell command",
		" " + divider,
		" │ R=/tmp/example-worktrees; for n in",
		" │ branch-a branch-b; do test -z \"$(git -C $R/$n status",
		" │ --porcelain)\" && git worktree remove $R/$n && rm -f $R/$n.owner.json && echo",
		" │ \"removed $n at 0:55\"; done; git branch -d branch-a | tail -1;",
		" │ tools/check.sh --root-checkout demo-1234 --rev 1234abcd",
		" │ 2>&1 | tail -1; cd $R/demo-1234/web || exit 1; test ! -e dist",
		" │ && npm run build 2>&1 | tail -1; cat dist/BUILD.json",
		" " + divider,
		" │ Dangerous rm operation on possibly-empty variable path: $R/$n.owner.json in",
		" │ `rm -f $R/$n.owner.json` (rewrite it as \"${R:?}\"/\"${n:?}\".owner.json or use",
		" │ a literal path)",
		" " + countdownLine1,
		" " + countdownLine2,
		"",
		"",
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
		"",
	}, "\n")
}

func TestClaudeBashPermissionPromptReadsCommandWarningAndQuestion(t *testing.T) {
	dividers := []struct {
		name string
		line string
	}{
		{"dashed", strings.Repeat("┄", 70)},
		{"dotted", strings.Repeat("·", 70)},
		{"ascii-dots", strings.Repeat(".", 70)},
	}
	for _, tc := range dividers {
		t.Run(tc.name, func(t *testing.T) {
			screen := claudeDangerousBashPrompt(
				tc.line,
				"⚠ Claude Code will automatically block this request in 0:55, to avoid holding",
				"up an unattended session",
			)
			m, ok := ReadMenu(screen, AssistantClaude, false)
			if !ok {
				t.Fatal("no menu read from Claude Bash permission prompt")
			}
			if got := labels(m); got != "Yes|No" {
				t.Fatalf("labels %q", got)
			}
			if m.Selected == nil || *m.Selected != 1 || !m.Numbered {
				t.Fatalf("menu %+v", m)
			}
			for _, want := range []string{
				"Bash command\nRun shell command",
				"R=/tmp/example-worktrees; for n in",
				"\"removed $n at 0:55\"; done;",
				"Dangerous rm operation on possibly-empty variable path: $R/$n.owner.json in",
				"⚠ Claude Code will automatically block this request if unanswered, to avoid holding up an unattended session",
				"\n\nDo you want to proceed?",
			} {
				if !strings.Contains(m.Question, want) {
					t.Fatalf("question missing %q:\n%s", want, m.Question)
				}
			}
			if strings.Contains(m.Question, tc.line) {
				t.Fatalf("inner divider leaked into question:\n%s", m.Question)
			}
		})
	}
}

// The auto-block warning ticks every second (0:55 -> 0:54 -> ...; or "about N
// minutes/seconds" in accessible mode). Normalizing only that sentence keeps
// MenuFingerprint, MenuRevision, and Confirm stable across ticks without
// touching timestamps inside the command itself.
func TestClaudeAutoBlockCountdownDoesNotInvalidateFingerprintOrConfirm(t *testing.T) {
	divider := strings.Repeat("┄", 70)
	variants := []struct {
		name string
		l1   string
		l2   string
	}{
		{"mmss-55", "⚠ Claude Code will automatically block this request in 0:55, to avoid holding", "up an unattended session"},
		{"mmss-54", "⚠ Claude Code will automatically block this request in 0:54, to avoid holding", "up an unattended session"},
		{"mmss-wrap-before-time", "⚠ Claude Code will automatically block this request in", "10:00, to avoid holding up an unattended session"},
		{"mmss-width-shift", "⚠ Claude Code will automatically block this request in 9:59, to avoid", "holding up an unattended session"},
		{"accessible-minute", "⚠ Claude Code will automatically block this request in about 1 minute, to avoid", "holding up an unattended session"},
		{"accessible-seconds", "⚠ Claude Code will automatically block this request in about 45 seconds, to", "avoid holding up an unattended session"},
	}
	base, ok := ReadMenu(claudeDangerousBashPrompt(divider, variants[0].l1, variants[0].l2), AssistantClaude, true)
	if !ok || base.Question == "" {
		t.Fatalf("base menu not read: ok=%v menu=%+v", ok, base)
	}
	baseFP := MenuFingerprint(base)
	baseRev := MenuRevision(base)
	for _, v := range variants[1:] {
		got, ok := ReadMenu(claudeDangerousBashPrompt(divider, v.l1, v.l2), AssistantClaude, true)
		if !ok {
			t.Fatalf("%s: no menu", v.name)
		}
		if got.Question != base.Question {
			t.Fatalf("%s: question drifted:\ngot:  %q\nwant: %q", v.name, got.Question, base.Question)
		}
		if MenuFingerprint(got) != baseFP {
			t.Fatalf("%s: fingerprint drifted across countdown tick", v.name)
		}
		if MenuRevision(got) != baseRev {
			t.Fatalf("%s: revision drifted across countdown tick", v.name)
		}
		if verdict := Confirm(1, &base, got); verdict != ConfirmSend {
			t.Fatalf("%s: Confirm = %s, want send", v.name, verdict)
		}
	}
	if !strings.Contains(base.Question, "at 0:55") {
		t.Fatalf("timestamp inside command body was altered:\n%s", base.Question)
	}
}

// A long command (20+ lines) still reaches its top rule and reads the full
// prompt, and a prompt whose top rule scrolled off a short terminal keeps its
// visible command, warning, and question prefixed with an ellipsis.
func TestClaudeLongAndClippedPermissionPromptsKeepTheirQuestion(t *testing.T) {
	divider := strings.Repeat("┄", 70)
	longLines := []string{
		"──────────────────────────────────────────────────────────────────────────",
		" Bash command",
		" Run shell command",
		" " + divider,
	}
	for i := 1; i <= 22; i++ {
		longLines = append(longLines, fmt.Sprintf(" │ echo step-%02d", i))
	}
	longLines = append(longLines,
		" "+divider,
		" │ Check path before removing temporary files",
		"",
		"",
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
	)
	full, ok := ReadMenu(strings.Join(longLines, "\n"), AssistantClaude, false)
	if !ok {
		t.Fatal("no menu on long permission prompt")
	}
	if !strings.HasPrefix(full.Question, "Bash command\nRun shell command\n\necho step-01\n") ||
		!strings.Contains(full.Question, "echo step-22") ||
		!strings.HasSuffix(full.Question, "\n\nDo you want to proceed?") {
		t.Fatalf("long question = %q", full.Question)
	}

	// Same prompt with its top rule and first 10 command lines scrolled off.
	clippedScreen := strings.Join(longLines[14:], "\n")
	clipped, ok := ReadMenu(clippedScreen, AssistantClaude, false)
	if !ok {
		t.Fatal("no menu on clipped permission prompt")
	}
	if !strings.HasPrefix(clipped.Question, "… echo step-11\n") ||
		!strings.Contains(clipped.Question, "Check path before removing temporary files") ||
		!strings.HasSuffix(clipped.Question, "\n\nDo you want to proceed?") {
		t.Fatalf("clipped question = %q", clipped.Question)
	}
}

// A turn marker above a stray list still blocks reading transcript text as the
// question, and an ellipsis line ("...") is not treated as an inner divider.
func TestClaudePermissionQuestionRespectsTurnBoundariesAndEllipsis(t *testing.T) {
	screen := strings.Join([]string{
		"──────────────────────────────────────────────────────────────────────────",
		"⏺ Previous assistant message",
		"  ⎿  tool output",
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
	}, "\n")
	m, ok := ReadMenu(screen, AssistantClaude, false)
	if !ok {
		t.Fatal("expected menu rows to still be recognized")
	}
	if m.Question != "" {
		t.Fatalf("transcript across turn marker leaked into question: %q", m.Question)
	}

	ellipsis := strings.Join([]string{
		"──────────────────────────────────────────────────────────────────────────",
		" Loading",
		" ...",
		" Still asking?",
		" ❯ 1. Yes",
		"   2. No",
	}, "\n")
	em, ok := ReadMenu(ellipsis, AssistantClaude, false)
	if !ok {
		t.Fatal("expected menu")
	}
	if !strings.Contains(em.Question, "...") {
		t.Fatalf("plain ellipsis was dropped as a divider: %q", em.Question)
	}
}

func TestClaudeFlushLeftAndDividerlessQuotedPermissionPrompt(t *testing.T) {
	divider := strings.Repeat("┄", 60)
	flushScreen := strings.Join([]string{
		"──────────────────────────────────────────────────────────────",
		" Bash command",
		" " + divider,
		" │ rm -rf /tmp/demo-build",
		" " + divider,
		" ⚠ Claude Code will automatically block this request in 0:42, to avoid holding",
		" up an unattended session",
		"",
		"",
		" Do you want to proceed?",
		"❯ 1. Yes",
		"  2. No",
	}, "\n")
	m, ok := ReadMenu(flushScreen, AssistantClaude, true)
	if !ok {
		t.Fatal("flush-left gated permission prompt was not read")
	}
	if !strings.Contains(m.Question, "rm -rf /tmp/demo-build") || !strings.HasSuffix(m.Question, "\n\nDo you want to proceed?") {
		t.Fatalf("flush-left question = %q", m.Question)
	}

	noDivider := strings.Join([]string{
		"──────────────────────────────────────────────────────────────",
		" Bash command",
		" │ rm -rf /tmp/demo-build",
		" ⚠ Claude Code will automatically block this request in 0:30, to avoid holding up an unattended session",
		"",
		"",
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
	}, "\n")
	nd, ok := ReadMenu(noDivider, AssistantClaude, false)
	if !ok {
		t.Fatal("dividerless permission prompt was not read")
	}
	want := "Bash command\n\nrm -rf /tmp/demo-build\n\n⚠ Claude Code will automatically block this request if unanswered, to avoid holding up an unattended session\n\nDo you want to proceed?"
	if nd.Question != want {
		t.Fatalf("dividerless question:\ngot:  %q\nwant: %q", nd.Question, want)
	}

	quotedCaretCommand := strings.Join([]string{
		"──────────────────────────────────────────────────────────────",
		" Bash command",
		" │ printf 'header\\n'",
		" │ › pattern-check",
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. No",
	}, "\n")
	qc, ok := ReadMenu(quotedCaretCommand, AssistantClaude, false)
	if !ok || !strings.Contains(qc.Question, "printf 'header\\n'") || !strings.Contains(qc.Question, "› pattern-check") {
		t.Fatalf("quoted command with leading caret clipped: ok=%v question=%q", ok, qc.Question)
	}
}
