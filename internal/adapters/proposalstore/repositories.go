// Package proposalstore persists its domain in the shared SQLite database.
package proposalstore

import "github.com/sainteye/clawdline/internal/adapters/sqlitedb"

type ProposalStore struct{ base *sqlitedb.DB }

func NewProposal(db *sqlitedb.DB) *ProposalStore { return &ProposalStore{base: db} }

type HandoverStore struct{ base *sqlitedb.DB }

func NewHandover(db *sqlitedb.DB) *HandoverStore { return &HandoverStore{base: db} }
