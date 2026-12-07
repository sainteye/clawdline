package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
)

// BrokerRow is one task as this store holds it.
type BrokerRow struct {
	ID         string
	Project    string
	Repository string
	Assistant  string
	State      string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	SecretHash string
	Record     json.RawMessage
	// Version is the row's compare-and-set counter: what a writer read, and
	// what its write must still find (D08). A new row is 0.
	Version int64
	// Texts is the task's long prose — its instructions, its summary — which
	// lives in its own table (D25, D26) so that nothing on the hot path reads
	// or decodes it. Nil on a row read without it (the beat's, the list's);
	// on a write, each field present is stored and an empty one removed.
	Texts map[string]string
	// GateRespawnFamily is set only while creating a verification-gate
	// descendant. Its separate unique ledger makes the one-descendant rule
	// survive concurrent requests and daemon restarts.
	GateRespawnFamily string
}

// ErrNoTask is "this store has never heard of that id". It is distinct from a
// read failure, which proves nothing about whether the task exists.
var ErrNoTask = errors.New("no such task")

const BrokerColumns = `id, project, repository, assistant, state, created_at, updated_at, secret_hash, record, version`

func ScanBroker(sc Scanner) (BrokerRow, error) {
	var row BrokerRow
	var created, updated int64
	var record string
	err := sc.Scan(&row.ID, &row.Project, &row.Repository, &row.Assistant, &row.State,
		&created, &updated, &row.SecretHash, &record, &row.Version)
	if err == sql.ErrNoRows {
		return BrokerRow{}, ErrNoTask
	}
	if err != nil {
		return BrokerRow{}, err
	}
	row.CreatedAt = time.Unix(created, 0)
	row.UpdatedAt = time.Unix(updated, 0)
	row.Record = json.RawMessage(record)
	return row, nil
}

type Scanner interface {
	Scan(dest ...any) error
}

func QueryBroker(ctx context.Context, base *sqlitedb.DB, query string, args ...any) ([]BrokerRow, error) {
	rows, err := base.Reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BrokerRow{}
	for rows.Next() {
		row, err := ScanBroker(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	base.RecordRead(int64(len(out)), 0)
	return out, rows.Err()
}
