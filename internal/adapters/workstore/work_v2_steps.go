package workstore

import (
	"context"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

func (s *ItemStore) workV2StepCounts(ctx context.Context, ids string) (map[string]ledger.WorkV2StepCounts, error) {
	out := map[string]ledger.WorkV2StepCounts{}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT work_id,
      COUNT(*),
      SUM(CASE WHEN done = 1 AND cancelled_at IS NULL THEN 1 ELSE 0 END),
      SUM(CASE WHEN cancelled_at IS NOT NULL THEN 1 ELSE 0 END)
    FROM work_v2_steps WHERE work_id IN (SELECT value FROM json_each(?)) GROUP BY work_id`, ids)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var workID string
		var total, doneCount, cancelled int
		if err := rows.Scan(&workID, &total, &doneCount, &cancelled); err != nil {
			return out, err
		}
		open := total - doneCount - cancelled
		if open < 0 {
			open = 0
		}
		out[workID] = ledger.WorkV2StepCounts{
			Total: total, Done: doneCount, Open: open, Cancelled: cancelled,
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	return out, nil
}
