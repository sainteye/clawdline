// Package apiperfstore implements apiperformance.SnapshotStore over an
// owner-local SQLite database with DELETE journaling and revision fencing.
package apiperfstore

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"github.com/sainteye/clawdline/internal/domain/apiperformance"
)

// Store is a SQLite-backed apiperformance.SnapshotStore.
type Store struct {
	db     *sql.DB
	path   string
	limits map[string]int64
}

// Open opens or initializes the owner-local API performance history database
// under dir/api-performance/history.sqlite using resolved capacity limits.
func Open(dir string, limits map[string]int64) (apiperformance.SnapshotStore, error) {
	caps := apiperformance.HardLimits()
	for k, v := range limits {
		if v > 0 {
			caps[k] = v
		}
	}
	sub := filepath.Join(dir, "api-performance")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(sub, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(sub, "history.sqlite")
	// Pre-create with owner-only access, before SQLite can create its journal.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		return nil, statErr
	}
	if info.Size() > 0 {
		// Inspect the fixed file header before opening SQLite: even opening
		// a foreign WAL database can checkpoint it on the last close.
		var header [18]byte
		_, readErr := f.ReadAt(header[:], 0)
		if readErr != nil || string(header[:16]) != "SQLite format 3\x00" || binary.BigEndian.Uint16(header[16:]) != 4096 {
			_ = f.Close()
			return nil, apiperformance.ErrUnavailable
		}
	}
	_ = f.Close()
	if err = os.Chmod(path, 0o600); err != nil {
		return nil, err
	}
	if info, e := os.Stat(path); e != nil || info.Size() > caps["store"] {
		return nil, apiperformance.ErrUnavailable
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	fail := func(e error) (apiperformance.SnapshotStore, error) {
		_ = db.Close()
		return nil, e
	}
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout(caps))
	defer cancel()
	for _, stmt := range []string{
		"PRAGMA busy_timeout=0",
		"PRAGMA journal_mode=DELETE",
		"PRAGMA synchronous=FULL",
		"PRAGMA page_size=4096",
	} {
		if _, err = db.ExecContext(ctx, stmt); err != nil {
			return fail(err)
		}
	}
	// Existing files keep their page format despite PRAGMA page_size. Refuse
	// another format rather than weakening the declared journal budget or
	// rewriting an existing database during background collection.
	var pageSize int64
	if err = db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil || pageSize != 4096 || caps["store"] < pageSize {
		return fail(apiperformance.ErrUnavailable)
	}
	for _, stmt := range []string{
		fmt.Sprintf("PRAGMA max_page_count=%d", caps["store"]/pageSize),
		"CREATE TABLE IF NOT EXISTS snapshot (id INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL, payload BLOB NOT NULL)",
		"INSERT OR IGNORE INTO snapshot VALUES (1,0,'')",
	} {
		if _, err = db.ExecContext(ctx, stmt); err != nil {
			return fail(err)
		}
	}
	return &Store{db: db, path: path, limits: caps}, nil
}

// Load reads the persisted snapshot bytes, revision, and current file size.
func (s *Store) Load() ([]byte, int64, int64, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout(s.limits))
	defer cancel()
	var revision int64
	var size int
	var payload []byte
	if err := s.db.QueryRowContext(ctx,
		"SELECT revision,length(payload),CASE WHEN length(payload)<=? THEN payload ELSE NULL END FROM snapshot WHERE id=1",
		s.limits["snapshot"],
	).Scan(&revision, &size, &payload); err != nil {
		return nil, 0, 0, false, err
	}
	if int64(size) > s.limits["snapshot"] {
		return nil, 0, 0, false, apiperformance.ErrUnavailable
	}
	storeBytes, hasStoreBytes := statSize(s.path)
	return payload, revision, storeBytes, hasStoreBytes, nil
}

// Write replaces the snapshot using compare-and-swap on revision so a losing
// concurrent daemon boot cannot overwrite a newer boot's history. Both Load and
// Write enforce the same snapshot cap resolved in Open.
func (s *Store) Write(revision int64, payload []byte) (int64, bool, error) {
	if int64(len(payload)) > s.limits["snapshot"] {
		return 0, false, apiperformance.ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout(s.limits))
	defer cancel()
	result, err := s.db.ExecContext(ctx,
		"UPDATE snapshot SET revision=revision+1,payload=? WHERE id=1 AND revision=?",
		payload, revision,
	)
	if err != nil {
		return 0, false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	if n != 1 {
		return 0, false, apiperformance.ErrUnavailable
	}
	storeBytes, hasStoreBytes := statSize(s.path)
	return storeBytes, hasStoreBytes, nil
}

func statSize(path string) (int64, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	return info.Size(), true
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func queryTimeout(limits map[string]int64) time.Duration {
	sec := limits["query_seconds"]
	if sec <= 0 {
		sec = apiperformance.MaxQuerySeconds
	}
	return time.Duration(sec) * time.Second
}
