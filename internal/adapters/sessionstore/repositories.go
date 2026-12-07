// Package sessionstore persists its domain in the shared SQLite database.
package sessionstore

import "github.com/sainteye/clawdline/internal/adapters/sqlitedb"

type Store struct{ base *sqlitedb.DB }

func New(db *sqlitedb.DB) *Store { return &Store{base: db} }

type BoardStore struct{ base *sqlitedb.DB }

func NewBoard(db *sqlitedb.DB) *BoardStore { return &BoardStore{base: db} }
