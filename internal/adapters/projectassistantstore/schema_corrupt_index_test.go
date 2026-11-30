package projectassistantstore

import (
	"context"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestLegacyCorruptBlobDoesNotBlockSchemaOrHealthyBots(t *testing.T) {
	ctx := context.Background()
	db, s, _ := testDB(t)
	e, _, _ := viewFixture(t, 25, 0, true)
	e.Context = snapshot(aggregate{Bot: e.Bot, Conversation: e.Conversation, Memory: e.Memory})
	if err := s.Restore(ctx, e); err != nil {
		t.Fatal(err)
	}

	// Simulate an existing DB that predates the additive JSON indexes and holds
	// corrupt non-JSON BLOB rows in another Bot's events and fact collections.
	for _, stmt := range []string{
		`DROP INDEX IF EXISTS project_assistant_event_bot_traces`,
		`DROP INDEX IF EXISTS project_assistant_bot_fact_room_turns`,
		`DROP INDEX IF EXISTS project_assistant_bot_fact_withdrawn_turns`,
		`DROP INDEX IF EXISTS project_assistant_bot_fact_open_turns`,
		`DROP INDEX IF EXISTS project_assistant_bot_fact_turn_message`,
		`DROP INDEX IF EXISTS project_assistant_bot_fact_work_turn`,
		`DROP INDEX IF EXISTS project_assistant_bot_fact_active_work`,
		`DROP INDEX IF EXISTS project_assistant_bot_fact_pending_perms`,
		`DROP INDEX IF EXISTS project_assistant_bot_fact_answered_memory_perms`,
		`DROP INDEX IF EXISTS project_assistant_bot_fact_team_perms`,
		`INSERT INTO project_assistant_events(machine,bot,event_id,data) VALUES('m1','bot-corrupt','ev-corrupt',CAST('{not-json' AS BLOB))`,
		`INSERT INTO project_assistant_bot_facts(machine,bot,collection,ord,member,data) VALUES('m1','bot-corrupt','Turns',1,'t-corrupt',CAST('{not-json' AS BLOB))`,
		`INSERT INTO project_assistant_bot_facts(machine,bot,collection,ord,member,data) VALUES('m1','bot-corrupt','Permissions',1,'p-corrupt',CAST('{not-json' AS BLOB))`,
		`INSERT INTO project_assistant_bot_facts(machine,bot,collection,ord,member,data) VALUES('m1','bot-corrupt','WorkLinks',1,'w-corrupt',CAST('{not-json' AS BLOB))`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	if err := (Installer{}).Install(ctx, db); err != nil {
		t.Fatalf("Install failed with corrupt legacy BLOB rows: %v", err)
	}

	views, err := NewReadViews(db)
	if err != nil {
		t.Fatal(err)
	}
	got, err := views.Read(ctx, app.ReadViewQuery{
		Request:              pa.ReadViewRequest{Key: e.Bot.Key, ConversationID: e.Conversation.ID, Mode: pa.ReadViewSnapshot, PageSize: 20},
		AuthorizationBinding: e.Bot.Key.MachineID,
		ByteLimit:            1 << 20,
		CursorByteLimit:      4096,
	})
	if err != nil {
		t.Fatalf("healthy Bot unreadable after corrupt legacy row: %v", err)
	}
	if got.Snapshot == nil || got.Snapshot.Bot.Key != e.Bot.Key {
		t.Fatalf("unexpected healthy snapshot: %+v", got.Snapshot)
	}
}
