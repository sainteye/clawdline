// Package sqlitedb owns the connection pools, write transactions and
// diagnostics for a SQLite database shared by several repositories.
package sqlitedb

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
)

// DBFile is the shared SQLite database under the state directory.
const DBFile = "clawdline.sqlite3"

type DB struct {
	dir   string
	db    *sql.DB
	rd    *sql.DB
	owner Owner

	stats  writeStats
	reads  readCounters
	prunes pruneCounters
}

type openConfig struct {
	schemas []string
	migrate func(*sql.DB) error
	upkeep  func(*sql.DB) error
}

// Option configures the caller's database initialization.
type Option func(*openConfig)

// WithSchema adds statements to apply before running migrations.
func WithSchema(schemas ...string) Option {
	return func(cfg *openConfig) { cfg.schemas = append(cfg.schemas, schemas...) }
}

// WithMigration sets the callback that upgrades the writer's schema.
func WithMigration(migrate func(*sql.DB) error) Option {
	return func(cfg *openConfig) { cfg.migrate = migrate }
}

// WithUpkeep sets the callback that runs after migrations and file permissions
// are applied, before the reader is opened.
func WithUpkeep(upkeep func(*sql.DB) error) Option {
	return func(cfg *openConfig) { cfg.upkeep = upkeep }
}

// Open creates or migrates the database and opens its writer and reader pools.
func Open(dir string, opts ...Option) (*DB, error) {
	var cfg openConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, DBFile)
	_, statErr := os.Stat(path)
	fresh := errors.Is(statErr, os.ErrNotExist)
	db, err := openWriter(path)
	if err != nil {
		return nil, err
	}
	var opened bool
	defer func() {
		if !opened {
			_ = db.Close()
		}
	}()
	if err := prepareDatabase(db, path, fresh, cfg); err != nil {
		return nil, err
	}
	rd, err := openReader(path)
	if err != nil {
		return nil, err
	}
	opened = true
	return &DB{dir: dir, db: db, rd: rd, owner: newOwner()}, nil
}

func openWriter(path string) (*sql.DB, error) {
	// The DSN reapplies the pragmas whenever the pool replaces its connection.
	// BEGIN IMMEDIATE takes the write right before a transaction's first read.
	dsn := path + "?_txlock=immediate&_busy_timeout=" + strconv.Itoa(busyTimeoutMS) +
		"&_journal_mode=WAL&_synchronous=FULL&_foreign_keys=1"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Writers on this handle queue here. Writers on other handles contend at
	// SQLite's lock and get ErrBusy if busy_timeout expires.
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, Classify(err)
	}
	return db, nil
}

func prepareDatabase(db *sql.DB, path string, fresh bool, cfg openConfig) error {
	// A fresh database can skip syncing each schema statement. An existing
	// database keeps FULL throughout because migrations can rewrite real rows.
	if fresh {
		if _, err := db.Exec("PRAGMA synchronous=OFF"); err != nil {
			return err
		}
	}
	if err := ApplyDDL(db, cfg.schemas...); err != nil {
		return err
	}
	if cfg.migrate != nil {
		if err := cfg.migrate(db); err != nil {
			return err
		}
	}
	// These files carry user data. Set permissions independently of the umask.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Chmod(path+suffix, 0o600)
	}
	if cfg.upkeep != nil {
		if err := cfg.upkeep(db); err != nil {
			return err
		}
	}
	if fresh {
		return durableAfterCreate(db)
	}
	return nil
}

// durableAfterCreate ends the unsynced schema creation of a new database:
// synchronous=FULL again on the one write connection, then a checkpoint that
// syncs the WAL and the database file, so what Open made is on disk when it
// returns, as it was when every statement synced itself.
func durableAfterCreate(db *sql.DB) error {
	if _, err := db.Exec("PRAGMA synchronous=FULL"); err != nil {
		return err
	}
	_, err := db.Exec("PRAGMA wal_checkpoint(FULL)")
	return err
}

// ReadConnections is how many read-only connections a handle keeps for
// reads made outside a write. A reader past it waits for one to come free, on
// its own context; writes never wait for a reader. Four covers the readers
// that arrive together — a Session snapshot, the broker's beat, the capacity
// beat and a console page — without holding a file handle per goroutine.
const ReadConnections = 4

// openReader opens the read-only pool on the same file, after Open's writer
// has created and migrated it. Each connection carries its own busy_timeout
// and query_only, as the writer's settings ride on its DSN.
func openReader(path string) (*sql.DB, error) {
	rd, err := sql.Open("sqlite", path+"?_busy_timeout="+strconv.Itoa(busyTimeoutMS)+
		"&_foreign_keys=1&_pragma=query_only(1)")
	if err != nil {
		return nil, err
	}
	rd.SetMaxOpenConns(ReadConnections)
	rd.SetMaxIdleConns(ReadConnections)
	if err := rd.Ping(); err != nil {
		rd.Close()
		return nil, Classify(err)
	}
	return rd, nil
}

// Writer returns the single-connection writer owned by DB. Use Write for
// transactions that participate in the process-wide write guard.
func (d *DB) Writer() *sql.DB { return d.db }

// Reader returns the query-only WAL pool owned by DB. Use Reading to guard
// repository reads against calls made from within a write callback.
func (d *DB) Reader() *sql.DB { return d.rd }

// Dir is the directory DB was opened in.
func (d *DB) Dir() string { return d.dir }

// Close closes the reader pool and the writer.
func (d *DB) Close() error {
	rerr := d.rd.Close()
	if err := d.db.Close(); err != nil {
		return err
	}
	return rerr
}
