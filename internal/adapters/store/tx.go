package store

import (
	"context"
	"database/sql"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
)

// ErrBusy reports a SQLite write lock timeout.
var ErrBusy = sqlitedb.ErrBusy

// ErrConflict reports a lost compare-and-set.
var ErrConflict = sqlitedb.ErrConflict

// ErrNestedWrite reports a store call from inside a write callback.
var ErrNestedWrite = sqlitedb.ErrNestedWrite

// InsideWrite reports whether the current goroutine is inside a write callback.
func InsideWrite() bool { return sqlitedb.InsideWrite() }

func classify(err error) error { return sqlitedb.Classify(err) }

func reading() error { return sqlitedb.Reading() }

func (s *Store) write(ctx context.Context, fn func(*sql.Tx) (int64, error)) error {
	return s.base.Write(ctx, fn)
}
