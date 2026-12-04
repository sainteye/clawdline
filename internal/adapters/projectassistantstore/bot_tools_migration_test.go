package projectassistantstore

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	_ "modernc.org/sqlite"
)

func TestExistingDiscoveryUsersKeepDiscoveryAndOtherBotsStartWithoutTools(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "tools.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		`CREATE TABLE project_assistant_bots (machine TEXT NOT NULL, bot TEXT NOT NULL, version INTEGER NOT NULL, data BLOB NOT NULL, PRIMARY KEY(machine,bot))`,
		`CREATE TABLE discovery_rounds (id TEXT PRIMARY KEY, machine TEXT NOT NULL, bot TEXT NOT NULL, project_id TEXT NOT NULL)`,
		`CREATE TABLE discovery_profiles (machine TEXT NOT NULL, project_id TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(machine, project_id))`,
		`INSERT INTO discovery_rounds VALUES('round','m','ran','p-ran')`,
		`INSERT INTO discovery_profiles VALUES('m','p-profile','{}')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	bot := func(id, project string, extra map[string]any) {
		value := map[string]any{"key": map[string]string{"machine_id": "m", "bot_id": id}, "project": map[string]string{"machine_id": "m", "project_id": project}}
		for k, v := range extra {
			value[k] = v
		}
		data, _ := json.Marshal(map[string]any{"Bot": value})
		if _, err := db.Exec(`INSERT INTO project_assistant_bots VALUES('m',?,1,?)`, id, data); err != nil {
			t.Fatal(err)
		}
	}
	bot("ran", "p-ran", nil)
	bot("profile", "p-profile", nil)
	bot("fresh", "p-fresh", nil)
	run := func() {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := enableExistingDiscovery(t.Context(), tx); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	tools := func(id string) []string {
		var raw []byte
		if err := db.QueryRow(`SELECT data FROM project_assistant_bots WHERE bot=?`, id).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var a aggregate
		if err := json.Unmarshal(raw, &a); err != nil {
			t.Fatal(id, err)
		}
		return a.Bot.Tools
	}
	run()
	for id, want := range map[string][]string{"ran": {"discovery"}, "profile": {"discovery"}, "fresh": nil} {
		if got := tools(id); !slices.Equal(got, want) {
			t.Fatalf("%s: tools %v, want %v", id, got, want)
		}
	}
	// The rule runs once: a Bot the person turns off later stays off.
	if _, err := db.Exec(`UPDATE project_assistant_bots SET data=CAST(json_remove(CAST(data AS TEXT),'$.Bot.tools') AS BLOB) WHERE bot='ran'`); err != nil {
		t.Fatal(err)
	}
	run()
	if got := tools("ran"); got != nil {
		t.Fatalf("a second start re-enabled Discovery: %v", got)
	}
}

// A database without Discovery tables has no Discovery history: it is marked
// done, so Discovery data that arrives later never turns a tool on.
func TestADatabaseWithoutDiscoveryHistoryIsMarkedDone(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "tools.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE project_assistant_bots (machine TEXT NOT NULL, bot TEXT NOT NULL, version INTEGER NOT NULL, data BLOB NOT NULL, PRIMARY KEY(machine,bot))`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := enableExistingDiscovery(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var done int
	if err := db.QueryRow(`SELECT count(*) FROM project_assistant_tool_migrations WHERE id='discovery'`).Scan(&done); err != nil || done != 1 {
		t.Fatalf("marker %d %v", done, err)
	}
}
