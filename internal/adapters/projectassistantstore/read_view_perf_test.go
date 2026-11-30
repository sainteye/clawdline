package projectassistantstore

import (
	"database/sql"
	"strings"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestReadNativeContextFactsLoadsOnlyTargetTurnAndBinding(t *testing.T) {
	db, s, _ := testDB(t)
	e, _, current := viewFixture(t, 25, 0, true)
	e.Context = snapshot(aggregate{Bot: e.Bot, Conversation: e.Conversation, Memory: e.Memory})
	if err := s.Restore(testContext, e); err != nil {
		t.Fatal(err)
	}
	// Corrupt an unrelated message row to prove ReadNativeContextFacts never
	// deserializes the Bot's full message/fact history.
	if _, err := db.Exec(`UPDATE project_assistant_bot_facts SET data=? WHERE machine=? AND bot=? AND collection=? AND member=?`,
		[]byte("not-json"), e.Bot.Key.MachineID, e.Bot.Key.BotID, factMessages, "m001"); err != nil {
		t.Fatal(err)
	}
	facts, err := s.ReadNativeContextFacts(testContext, e.Bot.Key, "t18")
	if err != nil {
		t.Fatalf("ReadNativeContextFacts failed: %v", err)
	}
	if facts.Bot.Key != e.Bot.Key || facts.Conversation.ID != e.Conversation.ID || facts.Memory.Revision != e.Memory.Revision {
		t.Fatalf("unexpected header facts: %+v", facts)
	}
	if facts.Turn == nil || facts.Turn.ID != "t18" || facts.Turn.State != pa.TurnRunning {
		t.Fatalf("expected running turn t18, got %+v", facts.Turn)
	}
	if facts.Binding == nil || facts.Binding.Fence != current {
		t.Fatalf("expected current binding %+v, got %+v", current, facts.Binding)
	}

	missingTurn, err := s.ReadNativeContextFacts(testContext, e.Bot.Key, "missing-turn")
	if err != nil {
		t.Fatalf("ReadNativeContextFacts with missing turn failed: %v", err)
	}
	if missingTurn.Turn != nil {
		t.Fatalf("expected nil turn for missing ID, got %+v", missingTurn.Turn)
	}
	if missingTurn.Binding == nil || missingTurn.Binding.Fence != current {
		t.Fatalf("expected current binding alongside nil turn, got %+v", missingTurn.Binding)
	}

	if _, err := s.ReadNativeContextFacts(testContext, pa.BotKey{MachineID: e.Bot.Key.MachineID, BotID: "missing-bot"}, "t18"); pa.Code(err) != pa.NotFound {
		t.Fatalf("expected pa_not_found for missing bot, got %v", err)
	}
}

func explainPlanDetails(t *testing.T, db *sql.DB, stmt string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(testContext, "EXPLAIN QUERY PLAN "+stmt, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN failed: %v", err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

func TestTraceQueriesUseTraceEventPartialIndex(t *testing.T) {
	db, s, _ := testDB(t)
	e, _, _ := viewFixture(t, 25, 0, true)
	e.Context = snapshot(aggregate{Bot: e.Bot, Conversation: e.Conversation, Memory: e.Memory})
	if err := s.Restore(testContext, e); err != nil {
		t.Fatal(err)
	}
	stmt := viewTraceCTE() + ` SELECT total,bad FROM summary`
	plan := explainPlanDetails(t, db, stmt, e.Bot.Key.MachineID, e.Bot.Key.BotID, e.Bot.Key.MachineID, e.Bot.Key.BotID)
	for _, want := range []string{
		"project_assistant_event_bot_traces",
		"project_assistant_bot_fact_room_turns",
	} {
		if !strings.Contains(plan, want) {
			t.Fatalf("expected traces query to use %s, got:\n%s", want, plan)
		}
	}

	timelinePlan := explainPlanDetails(t, db, viewTimelineSQL(),
		e.Bot.Key.MachineID, e.Bot.Key.BotID, true, false, 0, 0, "", 21,
		e.Bot.Key.MachineID, e.Bot.Key.BotID, e.Bot.Key.BotID, 1<<20, 1<<20, 1<<20, 1<<20)
	for _, want := range []string{
		"project_assistant_bot_fact_room_turns (machine=? AND bot=? AND collection=? AND <expr>=?)",
		"project_assistant_bot_fact_withdrawn_turns (machine=? AND bot=? AND collection=? AND <expr>=?)",
		"project_assistant_bot_fact_turn_message (machine=? AND bot=? AND collection=? AND <expr>=?)",
		"project_assistant_bot_fact_work_turn (machine=? AND bot=? AND collection=? AND <expr>=?)",
		"project_assistant_bot_fact_team_perms (machine=? AND bot=? AND collection=? AND <expr>=?)",
	} {
		if !strings.Contains(timelinePlan, want) {
			t.Fatalf("expected timeline query to use %s, got:\n%s", want, timelinePlan)
		}
	}
}
