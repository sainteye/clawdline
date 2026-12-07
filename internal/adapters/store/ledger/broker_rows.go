package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	domainledger "github.com/sainteye/clawdline/internal/domain/ledger"
)

type BrokerRow = domainledger.BrokerRow

var ErrNoTask = domainledger.ErrNoTask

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
