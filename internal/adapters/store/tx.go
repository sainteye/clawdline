package store

import (
	"context"
	"database/sql"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
)

func classify(err error) error { return sqlitedb.Classify(err) }

func reading() error { return sqlitedb.Reading() }

func (s *Store) write(ctx context.Context, fn func(*sql.Tx) (int64, error)) error {
	return s.base.Write(ctx, fn)
}
