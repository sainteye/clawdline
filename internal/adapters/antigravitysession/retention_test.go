package antigravitysession

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestCompactInactiveToolOutputsCompactsOnlyOldIdleConversations(t *testing.T) {
	dir := t.TempDir()
	store, err := openHistory(dir)
	if err != nil {
		t.Fatalf("openHistory: %v", err)
	}
	t.Cleanup(func() { _ = store.db.Close() })

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	oldAt := now.Add(-10 * 24 * time.Hour)
	recentAt := now.Add(-2 * 24 * time.Hour)
	bigOutput := strings.Repeat("line of verbose tool output\n", 200)
	bigDiff := strings.Repeat("+added diff line\n", 200)

	seedConv := func(id string, at time.Time, busy bool) *conversation {
		c := &conversation{
			store:      store,
			profile:    "default",
			generation: "g1",
			busy:       busy,
			tools:      map[string]int{},
			textIndex:  -1,
			row: session.Session{
				ID:             id,
				ConversationID: "native-" + id,
				CWD:            filepath.Join(dir, id),
				Assistant:      session.AssistantAntigravity,
				Backend:        session.BackendOwned,
				Binding:        session.BindingProtocol,
				Activity:       session.Activity{At: at},
			},
		}
		c.ordinal = 1
		if err := c.saveEntry(1, "", contract.TranscriptEntry{
			Role: "user", Text: "please inspect logs", At: at.Unix(),
		}); err != nil {
			t.Fatal(err)
		}
		c.ordinal = 2
		if err := c.saveEntry(2, "t-big", contract.TranscriptEntry{
			Role: "tool", Tool: "run_command", At: at.Unix(),
			Activity: &contract.TranscriptActivity{
				Status: "completed",
				Result: bigOutput,
			},
			FileChanges: []contract.TranscriptFileChange{
				{Path: "a.go", UnifiedDiff: bigDiff},
			},
		}); err != nil {
			t.Fatal(err)
		}
		c.ordinal = 3
		if err := c.saveEntry(3, "", contract.TranscriptEntry{
			Role: "assistant", Text: "here is the final answer", At: at.Unix(),
		}); err != nil {
			t.Fatal(err)
		}
		return c
	}

	oldIdle := seedConv("owned:acp:OLDIDLE", oldAt, false)
	recentIdle := seedConv("owned:acp:RECENT", recentAt, false)
	oldBusy := seedConv("owned:acp:OLDBUSY", oldAt, true)

	h := &Host{
		store: store,
		rows: map[string]*conversation{
			oldIdle.row.ID:    oldIdle,
			recentIdle.row.ID: recentIdle,
			oldBusy.row.ID:    oldBusy,
		},
	}

	rep, err := h.CompactInactiveToolOutputs(context.Background(), now, 7*24*time.Hour, 500)
	if err != nil {
		t.Fatalf("CompactInactiveToolOutputs: %v", err)
	}
	if rep.Conversations != 1 || rep.Entries != 1 || rep.SavedBytes <= 4000 {
		t.Fatalf("unexpected report: %+v", rep)
	}

	// Verify old idle conversation kept user/assistant entries and ordinals, while tool output was compacted.
	page, err := h.TranscriptPage(context.Background(), oldIdle.row, 10, 0, "")
	if err != nil {
		t.Fatalf("TranscriptPage oldIdle: %v", err)
	}
	if len(page.Entries) != 3 {
		t.Fatalf("entries len = %d, want 3", len(page.Entries))
	}
	if page.Entries[0].Text != "please inspect logs" || page.Entries[2].Text != "here is the final answer" {
		t.Fatalf("user/assistant messages altered: %+v", page.Entries)
	}
	toolEntry := page.Entries[1]
	if toolEntry.Activity == nil || !strings.Contains(toolEntry.Activity.Result, "[older tool output compacted]") {
		t.Fatalf("expected compacted tool result marker, got: %+v", toolEntry.Activity)
	}
	if len(toolEntry.FileChanges) != 0 {
		t.Fatalf("expected file changes to be cleared, got %d", len(toolEntry.FileChanges))
	}
	if len(toolEntry.Activity.Result) >= len(bigOutput) {
		t.Fatalf("expected tool result to shrink, got %d >= %d", len(toolEntry.Activity.Result), len(bigOutput))
	}

	// Verify recent and busy conversations remain completely untouched.
	for _, untouched := range []*conversation{recentIdle, oldBusy} {
		p, err := h.TranscriptPage(context.Background(), untouched.row, 10, 0, "")
		if err != nil {
			t.Fatal(err)
		}
		if p.Entries[1].Activity.Result != bigOutput || len(p.Entries[1].FileChanges) != 1 {
			t.Fatalf("conversation %s should not have been compacted", untouched.row.ID)
		}
	}

	// Second pass must be idempotent (0 entries, 0 bytes saved).
	rep2, err := h.CompactInactiveToolOutputs(context.Background(), now, 7*24*time.Hour, 500)
	if err != nil || rep2.Conversations != 0 || rep2.Entries != 0 || rep2.SavedBytes != 0 {
		t.Fatalf("second pass = (%+v, %v), want zero report", rep2, err)
	}

	// Regression: uncompactable tool entries with large non-result metadata (e.g.
	// long Command/Text) before a genuinely large tool result must not starve the
	// later entry when batch is small (batch=1).
	for ord := int64(4); ord <= 6; ord++ {
		oldIdle.ordinal = ord
		if err := oldIdle.saveEntry(ord, "t-meta", contract.TranscriptEntry{
			Role: "tool", Tool: "run_command", Text: strings.Repeat("x", 2000), At: oldAt.Unix(),
			Activity: &contract.TranscriptActivity{Status: "completed", Result: "ok"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	oldIdle.ordinal = 7
	if err := oldIdle.saveEntry(7, "t-after-meta", contract.TranscriptEntry{
		Role: "tool", Tool: "run_command", At: oldAt.Unix(),
		Activity: &contract.TranscriptActivity{Status: "completed", Result: bigOutput},
	}); err != nil {
		t.Fatal(err)
	}
	rep3, err := h.CompactInactiveToolOutputs(context.Background(), now, 7*24*time.Hour, 1)
	if err != nil || rep3.Entries != 1 || rep3.SavedBytes <= 2000 {
		t.Fatalf("small-batch pass past uncompactable entries = (%+v, %v), want 1 entry compacted", rep3, err)
	}
}
