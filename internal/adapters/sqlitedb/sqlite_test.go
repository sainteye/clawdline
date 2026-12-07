package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const exampleSchema = `CREATE TABLE entries (id INTEGER PRIMARY KEY)`

func openTestDB(t *testing.T, dir string, opts ...Option) *DB {
	t.Helper()
	db, err := Open(dir, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func readValue[T comparable](t *testing.T, row *sql.Row, want T) {
	t.Helper()
	var got T
	if err := row.Scan(&got); err != nil || got != want {
		t.Fatalf("query returned %v, %v; want %v", got, err, want)
	}
}

func TestOpenCreatesThenMigratesAndRestoresFullSync(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	for _, phase := range []struct {
		name string
		sync int
	}{{"create", 0}, {"reopen", 2}} {
		t.Run(phase.name, func(t *testing.T) {
			db := openTestDB(t, dir,
				WithSchema(`CREATE TABLE IF NOT EXISTS entries (id INTEGER PRIMARY KEY)`),
				WithMigration(func(writer *sql.DB) error {
					readValue(t, writer.QueryRow("PRAGMA synchronous"), phase.sync)
					return EnsureColumn(writer, "entries", "label", `ALTER TABLE entries ADD COLUMN label TEXT NOT NULL DEFAULT ''`)
				}),
				WithUpkeep(func(writer *sql.DB) error {
					readValue(t, writer.QueryRow("SELECT COUNT(label) FROM entries"), 0)
					return nil
				}),
			)
			if db.Dir() != dir {
				t.Fatalf("Dir() = %q; want %q", db.Dir(), dir)
			}
			if _, err := os.Stat(filepath.Join(dir, DBFile)); err != nil {
				t.Fatal(err)
			}
			readValue(t, db.Writer().QueryRow("PRAGMA synchronous"), 2)
			readValue(t, db.Reader().QueryRow("SELECT COUNT(label) FROM entries"), 0)
		})
	}
}

func TestOpenClosesWriterAfterInitializationFailure(t *testing.T) {
	dir := t.TempDir()
	wantErr := errors.New("migration stopped")
	var writer *sql.DB
	db, err := Open(dir, WithMigration(func(db *sql.DB) error {
		writer = db
		return wantErr
	}))
	if db != nil || !errors.Is(err, wantErr) {
		t.Fatalf("Open = %v, %v; want nil, migration error", db, err)
	}
	if err := writer.Ping(); err == nil {
		t.Fatal("writer from failed Open is still usable")
	}
	reopened := openTestDB(t, dir, WithSchema(exampleSchema))
	if _, err := reopened.Writer().Exec("INSERT INTO entries VALUES (1)"); err != nil {
		t.Fatal(err)
	}
}

func TestOpenSeparatesWALWriterAndReader(t *testing.T) {
	db := openTestDB(t, t.TempDir(), WithSchema(exampleSchema))
	writer, reader := db.Writer(), db.Reader()
	if writer == reader || writer.Stats().MaxOpenConnections != 1 ||
		reader.Stats().MaxOpenConnections != ReadConnections {
		t.Fatalf("unexpected pool sizes: writer %+v, reader %+v", writer.Stats(), reader.Stats())
	}
	for _, pool := range []*sql.DB{writer, reader} {
		readValue(t, pool.QueryRow("PRAGMA journal_mode"), "wal")
		readValue(t, pool.QueryRow("PRAGMA busy_timeout"), 1000)
		readValue(t, pool.QueryRow("PRAGMA foreign_keys"), 1)
	}
	readValue(t, reader.QueryRow("PRAGMA query_only"), 1)
	if _, err := reader.Exec("INSERT INTO entries VALUES (1)"); err == nil {
		t.Fatal("query-only pool accepted a write")
	}

	tx, err := writer.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO entries VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	readValue(t, reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM entries"), 0)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	readValue(t, reader.QueryRow("SELECT COUNT(*) FROM entries"), 1)
}
