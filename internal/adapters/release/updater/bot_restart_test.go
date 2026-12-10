package updater

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestBotRestartWaitReadsTheCommittedBinding(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, StoreFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	encode := func(v any) string {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	exec(`PRAGMA journal_mode=WAL`)
	exec(`CREATE TABLE project_assistant_bots (machine TEXT, bot TEXT, data BLOB)`)
	exec(`CREATE TABLE project_assistant_bot_facts (machine TEXT, bot TEXT, collection TEXT, member TEXT, data BLOB)`)
	key := pa.BotKey{MachineID: "test-source", BotID: "thread-synthetic"}
	fence := pa.Fence{Key: key, BindingID: "current-binding", ConversationID: "chat", Generation: 1}
	now := time.Now()
	turn := pa.Turn{ID: "turn", Fence: fence, Origin: pa.BotRequestOrigin, State: pa.TurnRunning, StartedAt: &now}
	binding := pa.ExecutionBinding{Fence: fence, Agent: pa.Codex}
	exec(`INSERT INTO project_assistant_bots VALUES (?, ?, ?)`, key.MachineID, key.BotID,
		`{"Bot":{"name":"Synthetic peer"},"Conversation":{"active_turn_id":"turn"}}`)
	exec(`INSERT INTO project_assistant_bot_facts VALUES (?, ?, 'Turns', ?, ?)`, key.MachineID, key.BotID, turn.ID, encode(turn))
	exec(`INSERT INTO project_assistant_bot_facts VALUES (?, ?, 'Bindings', ?, ?)`, key.MachineID, key.BotID, fence.BindingID, encode(binding))
	var emitted []string
	env := Env{StateDir: dir, Poll: time.Millisecond, BotRestartReport: func(line string) {
		emitted = append(emitted, line)
		if strings.Contains(line, "may interrupt") {
			binding.NativeSessionID = "fixture-native-id"
			exec(`UPDATE project_assistant_bot_facts SET data=? WHERE collection='Bindings'`, encode(binding))
		}
	}}
	if env.botRestartReady(ctx) {
		t.Fatal("a turn without a resumable binding should defer an automatic update")
	}
	if !env.WaitForBotRestart(ctx) || !env.botRestartReady(ctx) {
		t.Fatal("the saved binding did not release the automatic update")
	}
	output := strings.Join(emitted, "\n")
	if len(emitted) != 3 || !strings.Contains(output, "Waiting for running Bot turns") ||
		!strings.Contains(output, key.BotID) || !strings.Contains(output, "native session saved for recovery") || strings.Contains(output, binding.NativeSessionID) {
		t.Fatalf("unexpected readiness report:\n%s", output)
	}
}

func TestBotRestartWaitEndsAtItsDeadline(t *testing.T) {
	var emitted []string
	e := Env{BotRestartReport: func(line string) { emitted = append(emitted, line) }}
	work := []projectassistantstore.RestartTurn{{BotID: "stalled", TurnID: "turn"}}
	ready := e.waitForBotRestart(t.Context(), func(ctx context.Context) ([]projectassistantstore.RestartTurn, error) {
		return work, ctx.Err()
	}, 10*time.Millisecond, time.Millisecond)
	if ready {
		t.Fatal("an expired wait should defer an automatic update")
	}
	if len(emitted) < 3 || !strings.Contains(emitted[len(emitted)-1], "may interrupt") || strings.Count(strings.Join(emitted, "\n"), "Waiting for running Bot turns") != 1 {
		t.Fatalf("no bounded restart decision: %q", emitted)
	}
}
