// Package store is the durable side of the domain: an event log, the
// projections derived from it, and the receipts that make a retry idempotent.
//
// SQLite rather than a directory of JSON files because the three writes that
// must happen together — the events, the projection they change, and the
// receipt that says the command was accepted — are one transaction or they are
// a race. The Swift app keeps ten JSON files and two SQLite ledgers with their
// own write paths, and a crash between two of them leaves a state nobody
// designed.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
)

type Store struct {
	base   *sqlitedb.DB
	images *imageFiles
	prunes eventPruneState
}

// DB lends the shared SQLite database to repositories that compose with Store.
// Store owns its lifetime.
func (s *Store) DB() *sqlitedb.DB { return s.base }

// Event is one persisted fact. Events are never edited: a correction is another
// event. They are deleted only by the retention rule (events_retention.go),
// which keeps every row a reader still needs.
type Event struct {
	Seq     int64           `json:"seq"`
	At      time.Time       `json:"at"`
	Kind    string          `json:"kind"`
	Subject string          `json:"subject"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// schema is what a fresh store is made with.
//
// Five tables an older store may still hold are not in it, and nothing reads
// or writes them any more (docs/design-decisions.md D07, D38): `tasks`,
// `obligations` and `receipts`, which were the older dispatch skeleton's —
// a second table of tasks the broker's claims could not see, a second copy of
// what is owed, a second spelling of a receipt — and `board` and
// `board_commands`, a board revision and its command receipts that no route
// ever wrote. A store that has them keeps them, untouched: removing a table
// from somebody's database is not this daemon's decision to make on the way
// past, and an unread table harms nobody.
const schema = `
CREATE TABLE IF NOT EXISTS events (
  seq     INTEGER PRIMARY KEY AUTOINCREMENT,
  at      INTEGER NOT NULL,
  kind    TEXT    NOT NULL,
  subject TEXT    NOT NULL,
  payload TEXT    NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS schedules (
  id        TEXT    PRIMARY KEY,
  name      TEXT    NOT NULL,
  spec      TEXT    NOT NULL,
  assistant TEXT    NOT NULL,
  dir       TEXT    NOT NULL,
  brief     TEXT    NOT NULL,
  claims    TEXT    NOT NULL DEFAULT '[]',
  enabled   INTEGER NOT NULL DEFAULT 1,
  last_run   INTEGER NOT NULL DEFAULT 0,
  last_task  TEXT    NOT NULL DEFAULT '',
  first_seen INTEGER NOT NULL DEFAULT 0
);
`

// migrate adds columns that CREATE TABLE IF NOT EXISTS cannot.
//
// A store that already exists keeps its old shape forever under that
// statement, so a column added later is missing exactly where it matters — on
// the machines that have been running longest. Each step is stated as what it
// wants rather than as a version number, so running it twice is a no-op and a
// store can arrive here from any age.
func migrate(db *sql.DB) error {
	steps := []struct {
		table, column, ddl string
	}{
		{"schedules", "first_seen", "ALTER TABLE schedules ADD COLUMN first_seen INTEGER NOT NULL DEFAULT 0"},
		// The row's version, for the compare-and-set every rewrite of a task
		// now is (D08, G13). A row from before it is version 0.
		{"broker_tasks", "version", "ALTER TABLE broker_tasks ADD COLUMN version INTEGER NOT NULL DEFAULT 0"},
	}
	for _, step := range steps {
		if err := sqlitedb.EnsureColumn(db, step.table, step.column, step.ddl); err != nil {
			return err
		}
	}
	return nil
}

func hasColumn(db *sql.DB, table, column string) (bool, error) {
	return sqlitedb.HasColumn(db, table, column)
}

// Open prepares the store under the daemon's own state root.
func Open(dir string) (*Store, error) {
	images := &imageFiles{dir: ReferenceImagesDir(dir)}
	base, err := sqlitedb.Open(dir,
		sqlitedb.WithSchema(schema, executionSchema),
		sqlitedb.WithMigration(openStoreSchema),
		sqlitedb.WithUpkeep(func(db *sql.DB) error {
			return openUpkeep(db, images, filepath.Join(dir, DBFile))
		}),
	)
	if err != nil {
		return nil, err
	}
	s := &Store{base: base, images: images}
	if _, err := s.SweepReferenceImages(context.Background(), time.Now()); err != nil {
		log.Printf("store: the reference-image sweep at open failed: %v", err)
	}
	return s, nil
}

// openStoreSchema keeps the order in which the store's tables and migrations
// were introduced, including the interleaved DDL for older databases.
func openStoreSchema(db *sql.DB) error {
	if err := openBroker(db); err != nil {
		return err
	}
	if err := migrate(db); err != nil {
		return err
	}
	if err := openSchedules(db); err != nil {
		return err
	}
	if err := openSessionBoards(db); err != nil {
		return err
	}
	if err := openSnippets(db); err != nil {
		return err
	}
	if err := openOps(db); err != nil {
		return err
	}
	if err := sqlitedb.ApplyDDL(db, toolLibrarySchema); err != nil {
		return err
	}
	if err := openSquad(db); err != nil {
		return err
	}
	if err := openW2(db); err != nil {
		return err
	}
	if err := openTodos(db); err != nil {
		return err
	}
	if err := openCoordination(db); err != nil {
		return err
	}
	if err := openWork(db); err != nil {
		return err
	}
	if err := openWorkV2(db); err != nil {
		return err
	}
	if err := sqlitedb.ApplyDDL(db, voiceWorkSchema); err != nil {
		return err
	}
	if err := migrateLegacyLandings(db); err != nil {
		return err
	}
	if err := openHumanInterventions(db); err != nil {
		return err
	}
	if err := openHandover(db); err != nil {
		return err
	}
	if err := openParticipation(db); err != nil {
		return err
	}
	if err := openCapacityPush(db); err != nil {
		return err
	}
	if err := openLatestEvents(db); err != nil {
		return err
	}
	if err := openUsage(db); err != nil {
		return err
	}
	if err := openWorkCursors(db); err != nil {
		return err
	}
	if err := openSessionRestore(db); err != nil {
		return err
	}
	if err := openSessionArchive(db); err != nil {
		return err
	}
	if err := openSquadLaunch(db); err != nil {
		return err
	}
	if err := sqlitedb.ApplyDDL(db, antigravityIntegrationSchema); err != nil {
		return err
	}
	return nil
}

// ReadConnectionsLimit is the bound registered for the query-only pool.
const ReadConnectionsLimit = sqlitedb.ReadConnections

// ReadPool is the read-only pool's own account, for the capacity register.
func (s *Store) ReadPool() sql.DBStats { return s.base.Reader().Stats() }

func (s *Store) Close() error { return s.base.Close() }

// Append records one thing that happened.
//
// It is deliberately not Commit. Commit is for a command: it carries a
// receipt so a retry replays rather than repeats. This is for a fact that has
// already occurred somewhere this process cannot undo — bytes typed into a
// terminal, a session taken away — and a fact has no retry semantics. Writing
// it through Commit would offer an idempotency this side cannot honour.
func (s *Store) Append(ctx context.Context, e Event) error {
	return s.base.TimedWrite(func() (int64, error) {
		_, err := s.base.Writer().ExecContext(ctx,
			`INSERT INTO events (at, kind, subject, payload) VALUES (?, ?, ?, ?)`,
			time.Now().Unix(), e.Kind, e.Subject, string(e.Payload))
		if err != nil {
			return 0, err
		}
		return 1, nil
	})
}

// AppendWithEffects records a fact and its notification intents together.
func (s *Store) AppendWithEffects(ctx context.Context, e Event, effects ...Effect) ([]int64, error) {
	var ids []int64
	err := s.write(ctx, func(tx *sql.Tx) (int64, error) {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO events (at, kind, subject, payload) VALUES (?, ?, ?, ?)`,
			time.Now().Unix(), e.Kind, e.Subject, string(e.Payload)); err != nil {
			return 0, err
		}
		for _, effect := range effects {
			id, err := s.insertEffect(ctx, tx, effect)
			if err != nil {
				return 0, err
			}
			ids = append(ids, id)
		}
		return int64(1 + len(effects)), nil
	})
	return ids, err
}

// Counts is what `doctor` reports about the store: how many facts it holds,
// and how many tasks the broker has recorded.
func (s *Store) Counts(ctx context.Context) (events, tasks int, err error) {
	q := func(sql string) (int, error) {
		var n int
		e := s.base.Reader().QueryRowContext(ctx, sql).Scan(&n)
		return n, e
	}
	if events, err = q(`SELECT COUNT(*) FROM events`); err != nil {
		return
	}
	tasks, err = q(`SELECT COUNT(*) FROM broker_tasks`)
	return
}
