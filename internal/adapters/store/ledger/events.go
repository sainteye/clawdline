// Package ledger contains shared SQLite row codecs and transaction operations.
package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
)

// Event is one persisted fact. Events are never edited: a correction is another
// event. They are deleted only by the retention rule (events_retention.go),
// which keeps every row a reader still needs.
type Event struct {
	Seq     int64           `json:"seq"`
	At      time.Time       `json:"at"`
	Kind    string          `json:"kind"`
	Subject string          `json:"subject"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Append records one thing that happened.
//
// It is deliberately not Commit. Commit is for a command: it carries a
// receipt so a retry replays rather than repeats. This is for a fact that has
// already occurred somewhere this process cannot undo — bytes typed into a
// terminal, a session taken away — and a fact has no retry semantics. Writing
// it through Commit would offer an idempotency this side cannot honour.
func Append(ctx context.Context, db *sqlitedb.DB, e Event) error {
	return db.TimedWrite(func() (int64, error) {
		_, err := db.Writer().ExecContext(ctx,
			`INSERT INTO events (at, kind, subject, payload) VALUES (?, ?, ?, ?)`,
			time.Now().Unix(), e.Kind, e.Subject, string(e.Payload))
		if err != nil {
			return 0, err
		}
		return 1, nil
	})
}

// insertEvents appends events inside a transaction somebody else owns.
func InsertEvents(ctx context.Context, tx *sql.Tx, events []Event) error {
	now := time.Now().Unix()
	for _, e := range events {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO events (at, kind, subject, payload) VALUES (?, ?, ?, ?)`,
			now, e.Kind, e.Subject, string(e.Payload)); err != nil {
			return err
		}
	}
	return nil
}
