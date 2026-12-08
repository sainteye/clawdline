// Package taskstore persists broker tasks, coordination, effects, and receipts
// in the daemon's shared SQLite database.
package taskstore

import (
	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	domainledger "github.com/sainteye/clawdline/internal/domain/ledger"
)

type BrokerRow = ledger.BrokerRow
type Event = ledger.Event
type Effect = ledger.Effect
type ReceiptKey = ledger.ReceiptKey
type ReceiptAnswer = ledger.ReceiptAnswer
type RootLanding = domainledger.RootLanding

const (
	EffectPending = ledger.EffectPending
	EffectStarted = ledger.EffectStarted
	EffectDone    = ledger.EffectDone
	EffectFailed  = ledger.EffectFailed
	EffectUnknown = ledger.EffectUnknown
)

var ErrNoTask = ledger.ErrNoTask
var ErrConflict = sqlitedb.ErrConflict
var ErrNestedWrite = sqlitedb.ErrNestedWrite

func reading() error           { return sqlitedb.Reading() }
func classify(err error) error { return sqlitedb.Classify(err) }

// Repositories lends task persistence access to one database. The caller owns
// the database and its lifetime.
type Repositories struct {
	Broker   *TaskStore
	Notices  *NoticeStore
	Coord    *CoordStore
	Outbox   *OutboxStore
	Receipts *ReceiptStore
}

func New(db *sqlitedb.DB) *Repositories {
	return &Repositories{
		Broker:   &TaskStore{db},
		Notices:  &NoticeStore{db},
		Coord:    &CoordStore{db},
		Outbox:   &OutboxStore{db},
		Receipts: &ReceiptStore{db},
	}
}

type TaskStore struct{ base *sqlitedb.DB }
type NoticeStore struct{ base *sqlitedb.DB }
type CoordStore struct{ base *sqlitedb.DB }
type OutboxStore struct{ base *sqlitedb.DB }
type ReceiptStore struct{ base *sqlitedb.DB }
