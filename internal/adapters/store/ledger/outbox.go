package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// Effect is one row of the outbox.
type Effect struct {
	ID         int64
	Kind       string
	Subject    string
	Payload    json.RawMessage
	State      string
	Owner      string
	Attempts   int
	CreatedAt  time.Time
	StartedAt  time.Time
	FinishedAt time.Time
	Outcome    string
	// Receipt is the request receipt this effect answers, when a request is
	// waiting on it: finishing the effect completes the receipt in the same
	// transaction (D03).
	Receipt *ReceiptKey
}

// Effect states.
const (
	EffectPending = "pending"
	EffectStarted = "started"
	EffectDone    = "done"
	EffectFailed  = "failed"
	EffectUnknown = "unknown"
)

const EffectColumns = `id, kind, subject, payload, state, owner, attempts, created_at, started_at, finished_at,
  outcome, receipt_scope, receipt_actor, receipt_key`

func ScanEffect(sc Scanner) (Effect, error) {
	var e Effect
	var payload, scope, actor, key string
	var created, started, finished int64
	if err := sc.Scan(&e.ID, &e.Kind, &e.Subject, &payload, &e.State, &e.Owner, &e.Attempts,
		&created, &started, &finished, &e.Outcome, &scope, &actor, &key); err != nil {
		return Effect{}, err
	}
	e.Payload = json.RawMessage(payload)
	e.CreatedAt, e.StartedAt, e.FinishedAt = TimeOrZero(created), TimeOrZero(started), TimeOrZero(finished)
	if scope != "" {
		e.Receipt = &ReceiptKey{Scope: scope, Actor: actor, Key: key}
	}
	return e, nil
}

func InsertEffect(ctx context.Context, tx *sql.Tx, owner string, e Effect) (int64, error) {
	var scope, actor, key string
	if e.Receipt != nil {
		scope, actor, key = e.Receipt.Scope, e.Receipt.Actor, e.Receipt.Key
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO outbox (kind, subject, payload, state, owner, created_at, receipt_scope, receipt_actor, receipt_key)
		 VALUES (?, ?, ?, 'pending', ?, ?, ?, ?, ?)`,
		e.Kind, e.Subject, string(e.Payload), owner, time.Now().Unix(), scope, actor, key)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}
