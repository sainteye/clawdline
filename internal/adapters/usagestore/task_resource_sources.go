package usagestore

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// TaskResourceSourcePage reads source-owned legacy boundaries without adopting
// their paths into the new resource register. Paging never truncates totals.
func (s *ResourceStore) TaskResourceSourcePage(ctx context.Context, after string) ([]ledger.BrokerRow, string, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, "", err
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT `+ledger.BrokerColumns+` FROM broker_tasks WHERE id>? ORDER BY id LIMIT ?`, after, taskresource.PageRowsLimit)
	if err != nil {
		return nil, "", sqlitedb.Classify(err)
	}
	defer rows.Close()
	out := []ledger.BrokerRow{}
	for rows.Next() {
		r, err := ledger.ScanBroker(rows)
		if err != nil {
			return nil, "", sqlitedb.Classify(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, "", sqlitedb.Classify(err)
	}
	next := ""
	if len(out) == taskresource.PageRowsLimit {
		next = out[len(out)-1].ID
	}
	return out, next, nil
}
