package workstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func (s *GateStore) DueWorkGateFeedback(ctx context.Context, limit int) ([]ledger.WorkGateFeedback, error) {
	if limit <= 0 || limit > contract.WorkGateDueRowsPerPassLimit {
		return nil, fmt.Errorf("verification feedback limit must be 1..%d", contract.WorkGateDueRowsPerPassLimit)
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT id,item_id,round_id,session_id,body,state,created_at,updated_at
    FROM work_v2_gate_feedback WHERE state IN ('accepted','executed') ORDER BY created_at,id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ledger.WorkGateFeedback{}
	for rows.Next() {
		var row ledger.WorkGateFeedback
		var created, updated int64
		if err := rows.Scan(&row.ID, &row.ItemID, &row.RoundID, &row.SessionID, &row.Body, &row.State,
			&created, &updated); err != nil {
			return nil, err
		}
		row.CreatedAt, row.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *GateStore) WorkGateFeedbacks(ctx context.Context, itemID string) ([]ledger.WorkGateFeedback, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT id,item_id,round_id,session_id,body,state,created_at,updated_at
    FROM work_v2_gate_feedback WHERE item_id=? ORDER BY created_at,id`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ledger.WorkGateFeedback{}
	for rows.Next() {
		var row ledger.WorkGateFeedback
		var created, updated int64
		if err := rows.Scan(&row.ID, &row.ItemID, &row.RoundID, &row.SessionID, &row.Body, &row.State,
			&created, &updated); err != nil {
			return nil, err
		}
		row.CreatedAt, row.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *GateStore) SetWorkGateFeedbackState(ctx context.Context, id, from, to string, at time.Time) error {
	return (&ItemStore{s.repository}).WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		res, err := tx.tx.ExecContext(ctx, `UPDATE work_v2_gate_feedback SET state=?,updated_at=? WHERE id=? AND state=?`,
			to, at.Unix(), id, from)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrConflict
		}
		tx.wrote++
		return nil
	})
}

func (s *GateStore) ObserveWorkGateFeedback(ctx context.Context, sessionID string, at time.Time) error {
	return (&ItemStore{s.repository}).WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		res, err := tx.tx.ExecContext(ctx, `UPDATE work_v2_gate_feedback SET state='observed',updated_at=?
      WHERE session_id=? AND state IN ('delivered','unknown')`, at.Unix(), sessionID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil {
			tx.wrote += n
		}
		return err
	})
}

func (s *GateStore) WorkGateRecentRounds(ctx context.Context, itemID string, limit int) ([]contract.WorkGateRound, bool, error) {
	if limit <= 0 || limit > contract.WorkGateRecentRoundsPerItemReadLimit {
		return nil, false, fmt.Errorf("verification history limit must be 1..%d", contract.WorkGateRecentRoundsPerItemReadLimit)
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT `+workGateRoundColumns+` FROM work_v2_gate_rounds
    WHERE item_id=? ORDER BY created_at DESC,id DESC LIMIT ?`, itemID, limit+1)
	if err != nil {
		return nil, false, err
	}
	out := []contract.WorkGateRound{}
	for rows.Next() {
		r, err := scanWorkGateRound(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, false, err
	}
	if err := rows.Close(); err != nil {
		return nil, false, err
	}
	truncated := len(out) > limit
	if truncated {
		out = out[:limit]
	}
	for n := range out {
		full, err := s.WorkGateRound(ctx, out[n].ID)
		if err != nil {
			return nil, false, err
		}
		out[n] = full
	}
	return out, truncated, nil
}

func (s *GateStore) WorkGateDetail(ctx context.Context, item work.ItemV2) (contract.WorkGateDetailRead, error) {
	rounds, truncated, err := s.WorkGateRecentRounds(ctx, item.ID, contract.WorkGateRecentRoundsPerItemReadLimit)
	if err != nil {
		return contract.WorkGateDetailRead{}, err
	}
	for n := range rounds {
		rounds[n] = publicWorkGateRound(rounds[n])
	}
	var metrics WorkGateMetrics
	var authorization *ledger.WorkGateAuthorization
	err = (&ItemStore{s.repository}).WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		var inner error
		metrics, inner = tx.Gates().WorkGateMetrics(item.ID)
		if inner != nil {
			return inner
		}
		current, inner := tx.Gates().WorkGateAuthorization(item)
		if inner == sql.ErrNoRows {
			return nil
		}
		if inner != nil {
			return inner
		}
		authorization = &current
		return nil
	})
	if err != nil {
		return contract.WorkGateDetailRead{}, err
	}
	detail := contract.WorkGateDetailRead{Acceptance: contract.WorkGateAcceptance{Criteria: item.AcceptanceCriteria,
		Version: item.AcceptanceVersion, Digest: item.AcceptanceDigest}, RecentRounds: rounds,
		RecentRoundsTruncated: truncated, Compact: contract.WorkGateCompactRead{PlanningGate: item.PlanningGate,
			VerifyGate: item.VerifyGate, GateSnapshotCycle: item.GateSnapshotCycle, Metrics: metrics.WorkGateMetrics}}
	if authorization != nil {
		detail.Compact.CurrentAuthorization = &contract.WorkGateAuthorizationSummary{Kind: authorization.Kind,
			Reason: authorization.Reason, CreatedAt: authorization.CreatedAt.Unix()}
	}
	if item.HasGateSnapshot() {
		detail.CycleSnapshot = &contract.WorkGateCycleSnapshot{Cycle: item.GateSnapshotCycle,
			CapturedAt: item.GateSnapshotAt.Unix(), PlanningGate: item.PlanningGate, VerifyGate: item.VerifyGate,
			CycleBaseCommit: item.CycleBaseCommit}
	}
	if len(rounds) != 0 {
		r := rounds[0]
		detail.Candidate = &r.Candidate
		summary := contract.WorkGateRoundSummary{ID: r.ID, State: r.State, CandidateCommit: r.Candidate.Commit,
			CriteriaDigest: r.Acceptance.Digest, CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt}
		if r.Result != nil {
			summary.Verdict = r.Result.Verdict
		}
		detail.Compact.LatestRound = &summary
	}
	row, err := scanWorkGateEscalation(s.base.Reader().QueryRowContext(ctx, `SELECT `+workGateEscalationColumns+`
    FROM work_v2_gate_escalations WHERE item_id=? AND state<>'resolved'`, item.ID))
	if err == nil {
		if row.Candidate != nil {
			candidate := publicWorkGateCandidate(*row.Candidate)
			row.Candidate = &candidate
		}
		detail.Compact.Escalation = &row.WorkGateEscalation
	} else if err != sql.ErrNoRows {
		return contract.WorkGateDetailRead{}, err
	}
	return detail, nil
}

// Public gate reads keep the immutable identity needed to understand a
// verdict, but never carry this machine's repository or worktree paths. The
// coordinator reads the stored round directly and retains both paths when it
// creates or validates the checker checkout.
func publicWorkGateCandidate(candidate contract.WorkGateCandidateReceipt) contract.WorkGateCandidateReceipt {
	candidate.Repository = ""
	candidate.Worktree = ""
	return candidate
}

func publicWorkGateRound(round contract.WorkGateRound) contract.WorkGateRound {
	round.Candidate = publicWorkGateCandidate(round.Candidate)
	return round
}

func (t *GateTx) exportableWorkGateRounds(item work.ItemV2) ([]contract.WorkGateRound, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT id FROM work_v2_gate_rounds r
    WHERE r.item_id=? AND r.state IN ('complete','stale','technical_failure')
      AND NOT EXISTS (SELECT 1 FROM work_v2_gate_authorizations a
        WHERE a.round_id=r.id AND a.invalidated_at IS NULL)
      AND NOT EXISTS (SELECT 1 FROM work_v2_gate_escalations e
        WHERE e.round_id=r.id AND e.state<>'resolved')
      AND NOT (r.cycle=? AND r.criteria_digest=? AND
        CASE WHEN json_valid(r.result) THEN json_extract(r.result,'$.verdict')='FAIL' ELSE 0 END
        AND COALESCE((SELECT consecutive_fails FROM work_v2_gate_metrics m WHERE m.item_id=r.item_id),0)>0)
    ORDER BY r.created_at,r.id`, item.ID, item.Cycle, item.AcceptanceDigest)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	out := make([]contract.WorkGateRound, 0, len(ids))
	for _, id := range ids {
		round, err := t.WorkGateRound(id)
		if err != nil {
			return nil, err
		}
		out = append(out, round)
	}
	return out, nil
}

func workGateExportDocument(item work.ItemV2, rounds []contract.WorkGateRound) WorkGateExport {
	publicRounds := make([]contract.WorkGateRound, len(rounds))
	for n := range rounds {
		publicRounds[n] = publicWorkGateRound(rounds[n])
	}
	document, _ := json.Marshal(struct {
		Protocol    string                   `json:"protocol"`
		ItemID      string                   `json:"item_id"`
		ItemVersion int64                    `json:"item_version"`
		Rounds      []contract.WorkGateRound `json:"rounds"`
	}{Protocol: "clawdline.work-gate-export.v1", ItemID: item.ID, ItemVersion: item.Version, Rounds: publicRounds})
	document = append(document, '\n')
	sum := sha256.Sum256(document)
	return WorkGateExport{ItemID: item.ID, ItemVersion: item.Version, SHA256: hex.EncodeToString(sum[:]),
		ByteCount: int64(len(document)), RoundCount: int64(len(rounds)), Document: document}
}

func (s *GateStore) ExportWorkGateDetails(ctx context.Context, itemID string) (WorkGateExport, error) {
	var out WorkGateExport
	err := (&ItemStore{s.repository}).WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		item, err := tx.Items().Item(itemID)
		if err != nil {
			return err
		}
		rounds, err := tx.Gates().exportableWorkGateRounds(item)
		if err != nil {
			return err
		}
		out = workGateExportDocument(item, rounds)
		return nil
	})
	return out, err
}

func (s *GateStore) PurgeWorkGateDetails(ctx context.Context, itemID string, expectedVersion int64,
	expectedDigest string, at time.Time) (int64, error) {
	var purged int64
	err := (&ItemStore{s.repository}).WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		item, err := tx.Items().Item(itemID)
		if err != nil {
			return err
		}
		if item.Version != expectedVersion {
			return ErrConflict
		}
		rounds, err := tx.Gates().exportableWorkGateRounds(item)
		if err != nil {
			return err
		}
		export := workGateExportDocument(item, rounds)
		if export.SHA256 != expectedDigest {
			return ErrConflict
		}
		for _, round := range rounds {
			for _, attempt := range round.Attempts {
				taskID := attempt.TaskID
				if taskID == "" {
					taskID = attempt.ID
				}
				if _, err := tx.tx.ExecContext(ctx, `INSERT INTO work_v2_gate_cleanup(task_id,state,created_at,updated_at)
            VALUES (?,'accepted',?,?) ON CONFLICT(task_id) DO NOTHING`, taskID, at.Unix(), at.Unix()); err != nil {
					return err
				}
			}
			res, err := tx.tx.ExecContext(ctx, `DELETE FROM work_v2_gate_rounds WHERE id=?`, round.ID)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			purged += n
		}
		next := item
		next.UpdatedAt = at
		if err := tx.Items().PutItem(item, next, "verification.details_purged", "person",
			encodeGate(map[string]any{"sha256": export.SHA256, "rounds": purged})); err != nil {
			return err
		}
		tx.wrote += purged
		return nil
	})
	return purged, err
}

func (s *GateStore) DueWorkGateCleanup(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 || limit > contract.WorkGateDueRowsPerPassLimit {
		return nil, fmt.Errorf("verification cleanup limit must be 1..%d", contract.WorkGateDueRowsPerPassLimit)
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT task_id FROM work_v2_gate_cleanup
    WHERE state='accepted' ORDER BY created_at,task_id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *GateStore) CompleteWorkGateCleanup(ctx context.Context, taskID string, _ time.Time) error {
	return (&ItemStore{s.repository}).WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		res, err := tx.tx.ExecContext(ctx, `DELETE FROM work_v2_gate_cleanup
      WHERE task_id=? AND state='accepted'`, taskID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrConflict
		}
		tx.wrote++
		return nil
	})
}

// Compile-time use of decode helpers guards accidental weakening when the
// schema changes independently of the generated contract.
var _ = decodeCandidate
var _ = decodeGateResult
