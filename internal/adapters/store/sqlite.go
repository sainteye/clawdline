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
	"log"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/schedulestore"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	"github.com/sainteye/clawdline/internal/adapters/taskstore"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/adapters/workstore"
)

type Store struct {
	base   *sqlitedb.DB
	Work   workstore.Repositories
	Tasks  *taskstore.Repositories
	prunes eventPruneState
}

// DB lends the shared SQLite database to repositories that compose with Store.
// Store owns its lifetime.
func (s *Store) DB() *sqlitedb.DB { return s.base }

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
`

// migrate adds columns that CREATE TABLE IF NOT EXISTS cannot.
//
// A store that already exists keeps its old shape forever under that
// statement, so a column added later is missing exactly where it matters — on
// the machines that have been running longest. Each step is stated as what it
// wants rather than as a version number, so running it twice is a no-op and a
// store can arrive here from any age.
func migrate(db *sql.DB) error {
	if err := schedulestore.EnsureLegacyColumns(db); err != nil {
		return err
	}
	return taskstore.EnsureBrokerVersion(db)
}

func hasColumn(db *sql.DB, table, column string) (bool, error) {
	return sqlitedb.HasColumn(db, table, column)
}

// Open prepares the store under the daemon's own state root.
func Open(dir string) (*Store, error) {
	return openWithMedia(dir, workstore.NewMediaFiles(dir, ReferenceImageBatchLimit, ReferenceImageOrphanAgeLimit))
}

func openWithMedia(dir string, images *workstore.MediaFiles) (*Store, error) {
	base, err := sqlitedb.Open(dir,
		sqlitedb.WithSchema(schema+schedulestore.LegacySchema, sessionstore.ExecutionSchema),
		sqlitedb.WithMigration(openStoreSchema),
		sqlitedb.WithUpkeep(func(db *sql.DB) error {
			return openUpkeep(db, images, filepath.Join(dir, DBFile))
		}),
	)
	if err != nil {
		return nil, err
	}
	s := &Store{
		base: base,
		Work: workstore.New(base, images, workPolicy(), func(ctx context.Context, tx *sql.Tx, wrote *int64) workstore.LandingTx {
			return taskstore.NewLandingTx(ctx, tx, wrote, WorkV2RootLandingLimit)
		}),
		Tasks: taskstore.New(base),
	}
	if _, err := s.Work.Media.SweepReferenceImages(context.Background(), time.Now()); err != nil {
		log.Printf("store: the reference-image sweep at open failed: %v", err)
	}
	return s, nil
}

// openStoreSchema keeps the order in which the store's tables and migrations
// were introduced, including the interleaved DDL for older databases.
func openStoreSchema(db *sql.DB) error {
	if err := taskstore.EnsureSchema(db); err != nil {
		return err
	}
	if err := migrate(db); err != nil {
		return err
	}
	if err := taskstore.MigrateBrokerNotices(db); err != nil {
		return err
	}
	if err := migrate(db); err != nil {
		return err
	}
	if err := schedulestore.EnsureSchema(db); err != nil {
		return err
	}
	if err := sessionstore.EnsureBoardSchema(db); err != nil {
		return err
	}
	if err := usagestore.EnsureSnippetSchema(db); err != nil {
		return err
	}
	if err := usagestore.EnsureOpsSchema(db); err != nil {
		return err
	}
	if err := sqlitedb.ApplyDDL(db, usagestore.ToolLibrarySchema); err != nil {
		return err
	}
	if err := squadstore.EnsureSchema(db); err != nil {
		return err
	}
	if err := taskstore.EnsureIntentSchema(db); err != nil {
		return err
	}
	if err := workstore.EnsureTodoSchema(db); err != nil {
		return err
	}
	if err := taskstore.EnsureCoordinationSchema(db); err != nil {
		return err
	}
	if err := workstore.EnsureSchema(db); err != nil {
		return err
	}
	if err := taskstore.MigrateLegacyLandings(db, WorkV2RootLandingLimit); err != nil {
		return err
	}
	if err := workstore.EnsureInterventionSchema(db); err != nil {
		return err
	}
	if err := proposalstore.EnsureHandoverSchema(db, usagestore.GoCacheSchema+usagestore.TaskResourceSchema); err != nil {
		return err
	}
	if err := proposalstore.EnsureSchema(db); err != nil {
		return err
	}
	if err := usagestore.EnsureCapacityPushSchema(db); err != nil {
		return err
	}
	if err := openLatestEvents(db); err != nil {
		return err
	}
	if err := usagestore.EnsureSchema(db); err != nil {
		return err
	}
	if err := workstore.EnsureCursorSchema(db); err != nil {
		return err
	}
	if err := sessionstore.EnsureRestoreSchema(db); err != nil {
		return err
	}
	if err := sessionstore.EnsureSchema(db); err != nil {
		return err
	}
	if err := squadstore.EnsureLaunchSchema(db); err != nil {
		return err
	}
	if err := sqlitedb.ApplyDDL(db, usagestore.AntigravityIntegrationSchema); err != nil {
		return err
	}
	return sessionstore.EnsureCodegraphSchema(db)
}

// ReadConnectionsLimit is the bound registered for the query-only pool.
const ReadConnectionsLimit = sqlitedb.ReadConnections

// ReadPool is the read-only pool's own account, for the capacity register.
func (s *Store) ReadPool() sql.DBStats { return s.base.Reader().Stats() }

func (s *Store) Close() error { return s.base.Close() }

func (s *Store) Append(ctx context.Context, e Event) error { return ledger.Append(ctx, s.base, e) }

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
			id, err := ledger.InsertEffect(ctx, tx, s.base.Owner().String(), effect)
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
