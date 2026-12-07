// Package squadstore persists its domain in the shared SQLite database.
package squadstore

import "github.com/sainteye/clawdline/internal/adapters/sqlitedb"

type Store struct{ base *sqlitedb.DB }

func New(db *sqlitedb.DB) *Store { return &Store{base: db} }

type LaunchStore struct{ base *sqlitedb.DB }

func NewLaunch(db *sqlitedb.DB) *LaunchStore { return &LaunchStore{base: db} }

func NewPackage(db *sqlitedb.DB) *PackageStore { return &PackageStore{base: db} }
