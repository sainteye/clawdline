// Package schedulestore persists its domain in the shared SQLite database.
package schedulestore

import "github.com/sainteye/clawdline/internal/adapters/sqlitedb"

type Store struct{ base *sqlitedb.DB }

func New(db *sqlitedb.DB) *Store { return &Store{base: db} }
