package sqlitedb

import "testing"

func TestHasColumnAndEnsureColumnAreSafeToRepeat(t *testing.T) {
	db := openTestDB(t, t.TempDir(), WithSchema(exampleSchema))
	writer := db.Writer()
	columnPresent := func(want bool) {
		t.Helper()
		if found, err := HasColumn(writer, "entries", "label"); err != nil || found != want {
			t.Fatalf("HasColumn = %v, %v; want %v", found, err, want)
		}
	}
	columnPresent(false)
	for range 2 {
		if err := EnsureColumn(writer, "entries", "label",
			`ALTER TABLE entries ADD COLUMN label TEXT NOT NULL DEFAULT 'legacy'`); err != nil {
			t.Fatal(err)
		}
		columnPresent(true)
	}
	if _, err := writer.Exec("INSERT INTO entries (id) VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	readValue(t, db.Reader().QueryRow("SELECT label FROM entries WHERE id=1"), "legacy")
}
