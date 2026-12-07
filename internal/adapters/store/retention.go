package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
)

// Retention: what the outbox and the receipts may forget, and when.
//
// A done effect is read by nothing that looks for work (AdoptEffects,
// OwnOpenEffects, the receipt and pause checks all ask for pending or
// started). Two kinds are read by subject whatever their state — the
// capacity push's latest outcome per row, and a pause's delivery history,
// which stops at its newest done — so for those the newest row of each
// subject is kept. Failed and unknown rows are never pruned: they are what a
// person may still have to look at.
//
// An expired receipt is a tombstone that tells a late resend "expired"
// instead of running it again. Every scope's window is at most a day, and
// the longest resend of a random key is the console's saved card, kept 24
// hours from its press (web/console/src/session/persist.ts KEPT_MS), so a
// week of tombstones covers it with room for a wrong clock. A key derived
// from the request's content can be sent again at any later time and still
// be the same request; those tombstones are kept for good.

const (
	// DoneEffectRetentionSecondsLimit is how long a done outbox row stays
	// after it finished: a week.
	DoneEffectRetentionSecondsLimit = 7 * 24 * 60 * 60
	// ReceiptTombstoneRetentionSecondsLimit is how long an expired receipt
	// with a random key stays after its request was first claimed: a week.
	ReceiptTombstoneRetentionSecondsLimit = 7 * 24 * 60 * 60
	// RetentionPruneBatchLimit is the most rows one prune deletes from one
	// table, so a first prune of a long history never holds the write lock
	// for long; the rest goes at the next maintenance pass.
	RetentionPruneBatchLimit = 500
	// BrokerNoticeAckedRetentionSecondsLimit is how long an acknowledged
	// broker completion notice is kept before batched deletion: 30 days.
	BrokerNoticeAckedRetentionSecondsLimit = 30 * 24 * 60 * 60
	// UsageTranscriptMissingCompactSecondsLimit is how long a transcript_missing
	// row keeps its rebuildable state JSON before compacting state to '{}':
	// 30 days. The row itself and its totals/lineage columns are never deleted.
	UsageTranscriptMissingCompactSecondsLimit = 30 * 24 * 60 * 60
	// WorkflowFailedRetentionSecondsLimit is how long failed workflow launches
	// and unreferenced snapshots are kept before batched deletion: 60 days.
	WorkflowFailedRetentionSecondsLimit = 60 * 24 * 60 * 60
)

// contentDerivedKeyPrefixes are the Idempotency-Key spellings computed from
// the request itself (cmd/clawdline task.go, task_cancel.go). A tombstone
// with one of them is never pruned.
var contentDerivedKeyPrefixes = []string{"gate-evidence-", "gate-result-", "task-cancel-"}

// PruneDoneEffects deletes at most RetentionPruneBatchLimit done effects that
// finished before now less DoneEffectRetentionSecondsLimit, keeping the newest
// row of each subject for every kind in keepLatest. It answers how many went.
func (s *Store) PruneDoneEffects(ctx context.Context, now time.Time, keepLatest []string) (int64, error) {
	cutoff := now.Add(-DoneEffectRetentionSecondsLimit * time.Second).Unix()
	keep := "0"
	args := []any{cutoff}
	if len(keepLatest) > 0 {
		keep = `SELECT MAX(id) FROM outbox WHERE kind IN (` + sessionstore.Placeholders(len(keepLatest)) + `) GROUP BY kind, subject`
		for _, k := range keepLatest {
			args = append(args, k)
		}
	}
	args = append(args, RetentionPruneBatchLimit)
	return s.prune(ctx, `DELETE FROM outbox WHERE id IN (
	  SELECT id FROM outbox WHERE state = 'done' AND finished_at > 0 AND finished_at < ?
	    AND id NOT IN (`+keep+`)
	  ORDER BY id LIMIT ?)`, args...)
}

// PruneReceiptTombstones deletes at most RetentionPruneBatchLimit expired
// receipts first claimed before now less ReceiptTombstoneRetentionSecondsLimit,
// never one whose key is derived from its request's content. It answers how
// many went.
func (s *Store) PruneReceiptTombstones(ctx context.Context, now time.Time) (int64, error) {
	cutoff := now.Add(-ReceiptTombstoneRetentionSecondsLimit * time.Second).Unix()
	var derived strings.Builder
	args := []any{cutoff}
	for _, p := range contentDerivedKeyPrefixes {
		derived.WriteString(` AND substr(key, 1, ?) <> ?`)
		args = append(args, len(p), p)
	}
	args = append(args, RetentionPruneBatchLimit)
	return s.prune(ctx, `DELETE FROM request_receipts WHERE rowid IN (
	  SELECT rowid FROM request_receipts WHERE state = 'expired' AND created_at < ?`+derived.String()+`
	  ORDER BY created_at LIMIT ?)`, args...)
}

func (s *Store) prune(ctx context.Context, query string, args ...any) (int64, error) {
	var n int64
	err := s.write(ctx, func(tx *sql.Tx) (int64, error) {
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, err
		}
		n, err = res.RowsAffected()
		return n, err
	})
	return n, err
}

// PruneBrokerNotices deletes at most RetentionPruneBatchLimit acknowledged
// broker completion notices older than BrokerNoticeAckedRetentionSecondsLimit.
// Pending, delivered, and dead-letter notices are never touched.
func (s *Store) PruneBrokerNotices(ctx context.Context, now time.Time) (int64, error) {
	cutoff := now.Add(-BrokerNoticeAckedRetentionSecondsLimit * time.Second).Unix()
	return s.prune(ctx, `DELETE FROM broker_notices WHERE notice_id IN (
	  SELECT notice_id FROM broker_notices
	  WHERE state = 'acknowledged' AND acknowledged_at > 0 AND acknowledged_at < ?
	  ORDER BY acknowledged_at ASC LIMIT ?)`, cutoff, RetentionPruneBatchLimit)
}

// CompactMissingUsageTranscripts shrinks only the large parser-cursor and
// daily-map portions of transcript_missing rows older than
// UsageTranscriptMissingCompactSecondsLimit while preserving DailyProjectVersion
// (so usageDue converges without rewriting) and every summary field read by
// FoldSession (Calls, WaitCalls, SidechainCalls, Compactions, PeakContext,
// CallsAbove, Above, Composition). Rows, lineage, spent, measured, and
// usage_daily summaries remain intact.
func (s *Store) CompactMissingUsageTranscripts(ctx context.Context, now time.Time) (int64, error) {
	cutoff := now.Add(-UsageTranscriptMissingCompactSecondsLimit * time.Second).UnixNano()
	type candidate struct {
		rowid int64
		raw   string
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT rowid, state FROM usage_transcripts
	  WHERE reason = ? AND read_at > 0 AND read_at < ?
	    AND COALESCE(json_extract(state, '$.compacted'), 0) = 0
	  ORDER BY read_at ASC LIMIT ?`, UsageTranscriptMissing, cutoff, RetentionPruneBatchLimit)
	if err != nil {
		return 0, err
	}
	var list []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.rowid, &c.raw); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	if len(list) == 0 {
		return 0, nil
	}
	var updated int64
	err = s.write(ctx, func(tx *sql.Tx) (int64, error) {
		for _, c := range list {
			compacted := compactUsageStateJSON(c.raw)
			res, err := tx.ExecContext(ctx,
				`UPDATE usage_transcripts SET state = ? WHERE rowid = ? AND reason = ?`,
				compacted, c.rowid, UsageTranscriptMissing)
			if err != nil {
				return updated, err
			}
			if n, err := res.RowsAffected(); err == nil {
				updated += n
			}
		}
		return updated, nil
	})
	return updated, err
}

func compactUsageStateJSON(raw string) string {
	var st transcript.LedgerState
	_ = json.Unmarshal([]byte(raw), &st)
	dpv := st.DailyProjectVersion
	if dpv == 0 {
		dpv = 1
	}
	slim := struct {
		transcript.LedgerState
		Compacted bool `json:"compacted,omitempty"`
	}{
		LedgerState: transcript.LedgerState{
			DailyProjectVersion: dpv,
			Assistant:           st.Assistant,
			Model:               st.Model,
			Calls:               st.Calls,
			WaitCalls:           st.WaitCalls,
			SidechainCalls:      st.SidechainCalls,
			Compactions:         st.Compactions,
			PeakContext:         st.PeakContext,
			CallsAbove:          st.CallsAbove,
			Above:               st.Above,
			Composition:         st.Composition,
		},
		Compacted: true,
	}
	b, err := json.Marshal(slim)
	if err != nil {
		return `{"daily_project_version":1,"compacted":true}`
	}
	return string(b)
}

// PruneFailedWorkflows deletes at most RetentionPruneBatchLimit failed
// workflow launches and unreferenced launch snapshots older than
// WorkflowFailedRetentionSecondsLimit. Pending/bound launches and bound
// workflow_conversations are never deleted.
func (s *Store) PruneFailedWorkflows(ctx context.Context, now time.Time) (int64, int64, error) {
	var tables int
	if err := s.base.Reader().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name IN ('workflow_launches','workflow_snapshots','workflow_conversations')`).Scan(&tables); err != nil {
		return 0, 0, err
	}
	if tables != 3 {
		return 0, 0, nil
	}
	cutoff := now.Add(-WorkflowFailedRetentionSecondsLimit * time.Second).Unix()
	launches, err := s.prune(ctx, `DELETE FROM workflow_launches WHERE id IN (
	  SELECT id FROM workflow_launches
	  WHERE state = 'failed' AND created_at > 0 AND created_at < ?
	  ORDER BY created_at ASC LIMIT ?)`, cutoff, RetentionPruneBatchLimit)
	if err != nil {
		return 0, 0, err
	}
	snapshots, err := s.prune(ctx, `DELETE FROM workflow_snapshots WHERE id IN (
	  SELECT id FROM workflow_snapshots
	  WHERE created_at > 0 AND created_at < ?
	    AND id NOT IN (SELECT snapshot_id FROM workflow_launches)
	    AND id NOT IN (SELECT snapshot_id FROM workflow_conversations)
	  ORDER BY created_at ASC LIMIT ?)`, cutoff, RetentionPruneBatchLimit)
	return launches, snapshots, err
}
