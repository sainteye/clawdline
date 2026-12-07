// Package usagestore persists its domain in the shared SQLite database.
package usagestore

import "github.com/sainteye/clawdline/internal/adapters/sqlitedb"

type UsageStore struct{ base *sqlitedb.DB }

func NewUsage(db *sqlitedb.DB) *UsageStore { return &UsageStore{base: db} }

type LibraryStore struct{ base *sqlitedb.DB }

func NewLibrary(db *sqlitedb.DB) *LibraryStore { return &LibraryStore{base: db} }

type ResourceStore struct{ base *sqlitedb.DB }

func NewResource(db *sqlitedb.DB) *ResourceStore { return &ResourceStore{base: db} }
