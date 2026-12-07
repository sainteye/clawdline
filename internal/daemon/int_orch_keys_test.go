package daemon

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/session"
)

func intOrchPrompt(command string, caret int) string {
	row := func(n int, label string) string {
		mark := "  "
		if n == caret {
			mark = "❯ "
		}
		return fmt.Sprintf("│ %s%d. %-40s│\n", mark, n, label)
	}
	return "✻ Working…\n\n" +
		"╭──────────────────────────────────────────────╮\n" +
		"│ Bash command                                 │\n" +
		"│                                              │\n" +
		"│   " + fmt.Sprintf("%-43s", command) + "│\n" +
		"│                                              │\n" +
		"│ Do you want to proceed?                      │\n" +
		row(1, "Yes") +
		row(2, "Yes, and don't ask again for rm") +
		row(3, "No, and tell Claude what to do (esc)") +
		"╰──────────────────────────────────────────────╯\n"
}

func intOrchFingerprintOf(t *testing.T, screen string) string {
	t.Helper()
	m, ok := session.ReadMenu(screen, session.AssistantClaude, true)
	if !ok {
		t.Fatalf("not a menu:\n%s", screen)
	}
	return session.MenuFingerprint(m)
}

func TestAFailureThatMayHaveTypedIsFiled(t *testing.T) {
	p := intOrchWaitingPane(intOrchPrompt("rm -rf build", 1))
	p.keyErr = errors.New("the pane went away mid-answer")
	s := intOrchPaneServer(t, p)
	first := intOrchSessionAction(t, s, "%4", "key", "press-1", `{"key":"1"}`)
	if first.Code != http.StatusBadGateway || intOrchRefusal(first) != "terminal_io_failed" {
		t.Fatalf("%d %s", first.Code, first.Body)
	}
	p.keyErr = nil
	again := intOrchSessionAction(t, s, "%4", "key", "press-1", `{"key":"1"}`)
	if again.Header().Get("Idempotent-Replayed") != "true" || intOrchRefusal(again) != "terminal_io_failed" {
		t.Fatalf("the retry was carried out again: %d %s", again.Code, again.Body)
	}
	if got := p.intOrchRecorded(); len(got) != 0 {
		t.Fatalf("typed %q", got)
	}
}

func TestAnAnswerRetriedUnderItsKeyIsPressedOnce(t *testing.T) {
	p := intOrchWaitingPane(intOrchPrompt("rm -rf build", 1))
	p.onKey = func(b []byte) {
		if string(b) == "\r" {
			p.intOrchShow(intOrchPrompt("rm -rf /", 1))
		}
	}
	s := intOrchPaneServer(t, p)
	expect := intOrchFingerprintOf(t, intOrchPrompt("rm -rf build", 1))
	body := `{"key":"1","expect":"` + expect + `"}`
	if rec := intOrchSessionAction(t, s, "%4", "key", "press-1", body); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	again := intOrchSessionAction(t, s, "%4", "key", "press-1", body)
	if again.Code != 200 || again.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("%d %s", again.Code, again.Body)
	}
	if got := p.intOrchRecorded(); len(got) != 2 || got[0] != "key:1" || got[1] != "key:\r" {
		t.Fatalf("pressed %q", got)
	}
}

func TestTheKeyRouteRefusesAnAnswerForAnotherQuestion(t *testing.T) {
	p := intOrchWaitingPane(intOrchPrompt("rm -rf /", 1))
	s := intOrchPaneServer(t, p)
	body := `{"key":"1","expect":"` + intOrchFingerprintOf(t, intOrchPrompt("rm -rf build", 1)) + `"}`
	rec := intOrchSessionAction(t, s, "%4", "key", "press-1", body)
	if rec.Code != http.StatusConflict || intOrchRefusal(rec) != "menu_moved" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := p.intOrchRecorded(); len(got) != 0 {
		t.Fatalf("typed %q at another question", got)
	}
	// Refused before typing, so not filed: a press of the same key once the
	// question is back is carried out.
	p.intOrchShow(intOrchPrompt("rm -rf build", 1))
	if rec := intOrchSessionAction(t, s, "%4", "key", "press-1", body); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if bad := intOrchSessionAction(t, s, "%4", "key", "", `{"key":"1","expect":"zz"}`); bad.Code != http.StatusBadRequest {
		t.Fatalf("a malformed expectation: %d %s", bad.Code, bad.Body)
	}
}

func intOrchWaitingPane(screen string) *intOrchPane {
	return &intOrchPane{item: session.Session{ID: "%4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		State: session.StateWaiting}, screen: screen}
}
