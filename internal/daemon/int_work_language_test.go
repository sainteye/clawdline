package daemon

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestBoardDeliveryUsesAgentLanguageForExistingSessions(t *testing.T) {
	for _, tag := range []string{"en", "zh-Hant", "ja"} {
		t.Run(tag, func(t *testing.T) {
			s, p, item := intWorkAssignmentServer(t, session.StateIdle)
			// Product and browser copy must not choose this task's language.
			if _, err := nextconfig.Open(s.broker.Ledger.Dir).Set(map[string]any{"language": tag, "product_language": "de"}); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			assigned, err := s.intWorkAssign(ctx, item.Item.ID, "local", item.Item.Version, "existing_session", p.s.ID, "", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			deliveries := p.intWorkDone()
			if len(deliveries) != 1 {
				t.Fatalf("assignment deliveries: %v", deliveries)
			}
			text := deliveries[0]
			if !strings.Contains(text, "BCP 47") || !strings.Contains(text, tag) || !strings.Contains(text, item.Item.Title) || !strings.Contains(text, item.Item.AcceptanceCriteria) || !strings.Contains(text, "clawdline item phase "+item.Item.ID+" implementing") {
				t.Fatalf("assignment lost task language, authored data or commands: %s", text)
			}
			phrase := "Clawdline assigned you Board item"
			if tag == "zh-Hant" {
				phrase = "指派給你"
			}
			if !strings.Contains(text, phrase) {
				t.Fatalf("assignment ignored %s: %s", tag, text)
			}
			// A reminder to an already running Session rereads the Agent preference.
			if _, err := nextconfig.Open(s.broker.Ledger.Dir).Set(map[string]any{"language": "zh-Hant"}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.intWorkService.Remind(ctx, item.Item.ID, assigned.Item.Version); err != nil {
				t.Fatal(err)
			}
			deliveries = p.intWorkDone()
			if len(deliveries) != 2 || !strings.Contains(deliveries[1], "看板項目提醒") || !strings.Contains(deliveries[1], "zh-Hant") {
				t.Fatalf("reminder did not read the new language: %v", deliveries)
			}
			// Reassign to a different conversation in the same fake terminal.
			p.s.ConversationID = "10000000-0000-4000-8000-000000000099"
			if _, err := s.intWorkAssign(ctx, item.Item.ID, "local", assigned.Item.Version, "existing_session", p.s.ID, "", "", nil); err != nil {
				t.Fatal(err)
			}
			deliveries = p.intWorkDone()
			if len(deliveries) != 3 || !strings.Contains(deliveries[2], "轉派給你") || !strings.Contains(deliveries[2], "停止處接續") {
				t.Fatalf("reassignment language: %v", deliveries)
			}
		})
	}
}

func TestBoardNewSessionKeepsLanguageAcrossStartupDialog(t *testing.T) {
	s, p, item, mu, shown := intWorkDialogServer(t)
	if _, err := nextconfig.Open(s.broker.Ledger.Dir).Set(map[string]any{"language": "zh-Hant"}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	assigned, err := s.intWorkAssign(ctx, item.Item.ID, "local", item.Item.Version, "new_session", "", "codex", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	root, err := s.broker.Coordination.RootAssignmentByID(ctx, assigned.Assignments[0].RootAssignment)
	if err != nil {
		t.Fatal(err)
	}
	brief, err := os.ReadFile(root.BriefPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(brief), "zh-Hant") || !strings.Contains(root.Assignment.Acceptance, "實作、驗證、合併與部署") || !strings.Contains(string(brief), item.Item.AcceptanceCriteria) {
		t.Fatalf("new Root lost language or authored acceptance: %s", brief)
	}
	// The first visible message belongs to the launch already accepted, even if
	// the preference changes while the person answers the startup dialog.
	if _, err := nextconfig.Open(s.broker.Ledger.Dir).Set(map[string]any{"language": "en"}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	*shown = intWorkOrchestratorScreen(t, "codex-composer")
	mu.Unlock()
	s.broker.Beat.Pass(ctx)
	deliveries := p.intWorkDone()
	if len(deliveries) != 1 || !strings.Contains(deliveries[0], "請先讀取") || !strings.Contains(deliveries[0], root.BriefPath) {
		t.Fatalf("Root startup message changed language: %v", deliveries)
	}
}
