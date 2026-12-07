package workstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// Gate detail is deliberately normalized from the item row. Rounds and
// attempts are mutable lifecycle receipts; events and authorization rows keep
// the append-only explanation of why a gate was opened or invalidated.
const workV2GateSchema = `
CREATE TABLE IF NOT EXISTS work_v2_gate_rounds (
  id TEXT PRIMARY KEY,
  item_id TEXT NOT NULL REFERENCES work_v2_items(id) ON DELETE CASCADE,
  cycle INTEGER NOT NULL,
  criteria TEXT NOT NULL,
  criteria_version INTEGER NOT NULL,
  criteria_digest TEXT NOT NULL,
  base_commit TEXT NOT NULL,
  candidate TEXT NOT NULL,
  checker_persona TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('queued','dispatching','running','complete','stale','technical_failure')),
  result TEXT NOT NULL DEFAULT '',
  stale_reason TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  finished_at INTEGER
);
CREATE INDEX IF NOT EXISTS work_v2_gate_rounds_item
  ON work_v2_gate_rounds(item_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS work_v2_gate_rounds_state
  ON work_v2_gate_rounds(state, updated_at, id);
CREATE TABLE IF NOT EXISTS work_v2_gate_attempts (
  id TEXT PRIMARY KEY,
  round_id TEXT NOT NULL REFERENCES work_v2_gate_rounds(id) ON DELETE CASCADE,
  attempt INTEGER NOT NULL CHECK (attempt IN (0,1)),
  state TEXT NOT NULL CHECK (state IN ('queued','dispatching','running','succeeded','failed','timed_out','stale')),
  task_id TEXT NOT NULL DEFAULT '',
  respawn_of TEXT NOT NULL DEFAULT '',
  failure_code TEXT NOT NULL DEFAULT '',
  next_retry_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  finished_at INTEGER,
  UNIQUE(round_id, attempt)
);
CREATE INDEX IF NOT EXISTS work_v2_gate_attempts_due
  ON work_v2_gate_attempts(next_retry_at, created_at, id)
  WHERE state IN ('queued','dispatching','running');
CREATE TABLE IF NOT EXISTS work_v2_gate_authorizations (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  item_id TEXT NOT NULL REFERENCES work_v2_items(id) ON DELETE CASCADE,
  round_id TEXT NOT NULL DEFAULT '',
  cycle INTEGER NOT NULL,
  criteria_version INTEGER NOT NULL,
  criteria_digest TEXT NOT NULL,
  candidate_commit TEXT NOT NULL,
  candidate_tree TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('pass','ai_override','person_override','technical_ai_override','technical_person_override')),
  actor TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  invalidated_at INTEGER,
  invalidated_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS work_v2_gate_authorizations_current
  ON work_v2_gate_authorizations(item_id, cycle, criteria_version, criteria_digest, created_at DESC)
  WHERE invalidated_at IS NULL;
CREATE TABLE IF NOT EXISTS work_v2_gate_escalations (
  id TEXT PRIMARY KEY,
  item_id TEXT NOT NULL REFERENCES work_v2_items(id) ON DELETE CASCADE,
  round_id TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL CHECK (kind IN ('third_fail','technical_verification')),
  state TEXT NOT NULL CHECK (state IN ('waiting_parent_owner','waiting_user','resolved')),
  reason TEXT NOT NULL,
  candidate TEXT NOT NULL DEFAULT '',
  consecutive_failures INTEGER NOT NULL DEFAULT 0,
  parent_owner TEXT NOT NULL DEFAULT '',
  waiting_since INTEGER NOT NULL DEFAULT 0,
  owner_offline_since INTEGER NOT NULL DEFAULT 0,
  promoted_at INTEGER NOT NULL DEFAULT 0,
  resolution TEXT NOT NULL DEFAULT '',
  resolution_reason TEXT NOT NULL DEFAULT '',
  resolved_at INTEGER NOT NULL DEFAULT 0,
  notification_state TEXT NOT NULL DEFAULT 'accepted'
    CHECK (notification_state IN ('accepted','executed','delivered','unknown','observed')),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS work_v2_gate_one_open_escalation
  ON work_v2_gate_escalations(item_id) WHERE state <> 'resolved';
CREATE INDEX IF NOT EXISTS work_v2_gate_escalations_due
  ON work_v2_gate_escalations(state, owner_offline_since, created_at, id);
CREATE TABLE IF NOT EXISTS work_v2_gate_feedback (
  id TEXT PRIMARY KEY,
  item_id TEXT NOT NULL REFERENCES work_v2_items(id) ON DELETE CASCADE,
  round_id TEXT NOT NULL REFERENCES work_v2_gate_rounds(id) ON DELETE CASCADE,
  session_id TEXT NOT NULL,
  body TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('accepted','executed','delivered','unknown','observed')),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS work_v2_gate_feedback_due
  ON work_v2_gate_feedback(state, created_at, id);
CREATE TABLE IF NOT EXISTS work_v2_gate_metrics (
  item_id TEXT PRIMARY KEY REFERENCES work_v2_items(id) ON DELETE CASCADE,
  rounds INTEGER NOT NULL DEFAULT 0,
  fails INTEGER NOT NULL DEFAULT 0,
  findings INTEGER NOT NULL DEFAULT 0,
  overrides INTEGER NOT NULL DEFAULT 0,
  consecutive_fails INTEGER NOT NULL DEFAULT 0,
  counter_cycle INTEGER NOT NULL DEFAULT 0,
  counter_digest TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS work_v2_gate_cleanup (
  task_id TEXT PRIMARY KEY,
  state TEXT NOT NULL CHECK (state IN ('accepted','executed')),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS work_v2_gate_cleanup_due ON work_v2_gate_cleanup(state,created_at,task_id);
`

var (
	ErrWorkGateRoundsFull = errors.New("verification round detail capacity full")
	ErrWorkGateActive     = errors.New("verification round already active")
	ErrWorkGateEscalated  = errors.New("verification escalation unresolved")
	ErrNoWorkGateRound    = errors.New("no such verification round")
)

// WorkGateAuthorization is the exact tuple that may open merging or later
// name a landing. Invalidated rows remain for audit and never authorize.
type WorkGateAuthorization struct {
	ItemID, RoundID, CriteriaDigest, CandidateCommit, CandidateTree string
	Cycle, CriteriaVersion                                          int64
	Kind, Actor, Reason                                             string
	CreatedAt, InvalidatedAt                                        time.Time
}

type WorkGateFeedback struct {
	ID, ItemID, RoundID, SessionID, Body, State string
	CreatedAt, UpdatedAt                        time.Time
}

// WorkGateEscalationRecord adds coordinator-only routing state to the public
// escalation contract. The public projection deliberately does not disclose
// session identifiers or notification internals.
type WorkGateEscalationRecord struct {
	contract.WorkGateEscalation
	ParentOwner, NotificationState, ResolutionReason string
	OwnerOfflineSince                                int64
}

type WorkGateDue struct {
	Round      contract.WorkGateRound
	Attempt    contract.WorkGateAttempt
	BaseCommit string
}

type WorkGateMetrics struct {
	contract.WorkGateMetrics
	ConsecutiveFails int64
	CounterCycle     int64
	CounterDigest    string
}

type WorkGateExport struct {
	ItemID, SHA256 string
	ItemVersion    int64
	ByteCount      int64
	RoundCount     int64
	Document       []byte
}

// WorkGateRoundDetailsPerItemCount is the fullest retained verification
// history for one item. Diagnostics reports the scope the limit actually
// refuses rather than the total population across unrelated items.
func (s *GateStore) WorkGateRoundDetailsPerItemCount(ctx context.Context) (int64, error) {
	var n int64
	err := s.base.Reader().QueryRowContext(ctx, `SELECT COALESCE(MAX(n),0) FROM (
      SELECT COUNT(*) n FROM work_v2_gate_rounds GROUP BY item_id)`).Scan(&n)
	return n, err
}

// WorkGateRoundDetailsPerStoreCount is every retained verification round.
func (s *GateStore) WorkGateRoundDetailsPerStoreCount(ctx context.Context) (int64, error) {
	var n int64
	err := s.base.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM work_v2_gate_rounds`).Scan(&n)
	return n, err
}

// WorkGateTasksPerRoundCount is the fullest persisted attempt lineage for
// one round. The initial task and its one bounded retry are both attempts.
func (s *GateStore) WorkGateTasksPerRoundCount(ctx context.Context) (int64, error) {
	var n int64
	err := s.base.Reader().QueryRowContext(ctx, `SELECT COALESCE(MAX(n),0) FROM (
      SELECT COUNT(*) n FROM work_v2_gate_attempts GROUP BY round_id)`).Scan(&n)
	return n, err
}

func openWorkV2Gates(db *sql.DB) error {
	if _, err := db.Exec(workV2GateSchema); err != nil {
		return err
	}
	has, err := sqlitedb.HasColumn(db, "work_v2_gate_rounds", "base_commit")
	if err != nil {
		return err
	}
	if !has {
		_, err = db.Exec(`ALTER TABLE work_v2_gate_rounds ADD COLUMN base_commit TEXT NOT NULL DEFAULT ''`)
	}
	return err
}

func encodeGate(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func decodeCandidate(raw string) (contract.WorkGateCandidateReceipt, error) {
	var out contract.WorkGateCandidateReceipt
	err := json.Unmarshal([]byte(raw), &out)
	return out, err
}

func decodeGateResult(raw string) (*contract.WorkGateResult, error) {
	if raw == "" {
		return nil, nil
	}
	result, err := contract.DecodeWorkGateResult([]byte(raw))
	return &result, err
}

func (t *GateTx) CreateWorkGateRound(round contract.WorkGateRound, baseCommit string) error {
	var perItem, total, active, escalation int64
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM work_v2_gate_rounds WHERE item_id=?`, round.ItemID).Scan(&perItem); err != nil {
		return err
	}
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM work_v2_gate_rounds`).Scan(&total); err != nil {
		return err
	}
	if perItem >= contract.WorkGateRoundDetailsPerItemLimit || total >= contract.WorkGateRoundDetailsPerStoreLimit {
		return ErrWorkGateRoundsFull
	}
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM work_v2_gate_rounds
      WHERE item_id=? AND state IN ('queued','dispatching','running')`, round.ItemID).Scan(&active); err != nil {
		return err
	}
	if active != 0 {
		return ErrWorkGateActive
	}
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM work_v2_gate_escalations
      WHERE item_id=? AND state<>'resolved'`, round.ItemID).Scan(&escalation); err != nil {
		return err
	}
	if escalation != 0 {
		return ErrWorkGateEscalated
	}
	if len(round.Attempts) != 1 || round.Attempts[0].Attempt != 0 || round.Attempts[0].RoundID != round.ID {
		return fmt.Errorf("a new verification round needs exactly attempt zero")
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_gate_rounds
      (id,item_id,cycle,criteria,criteria_version,criteria_digest,base_commit,candidate,checker_persona,state,result,
       stale_reason,created_at,updated_at,finished_at) VALUES (?,?,?,?,?,?,?,?,?,?,'','',?,?,NULL)`,
		round.ID, round.ItemID, round.Cycle, round.Acceptance.Criteria, round.Acceptance.Version,
		round.Acceptance.Digest, baseCommit, encodeGate(round.Candidate), round.CheckerPersona, round.State,
		round.CreatedAt, round.UpdatedAt)
	if err != nil {
		return err
	}
	a := round.Attempts[0]
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_gate_attempts
      (id,round_id,attempt,state,task_id,respawn_of,failure_code,next_retry_at,created_at,updated_at,finished_at)
      VALUES (?,?,?,?,?,?,?,0,?,?,NULL)`, a.ID, a.RoundID, a.Attempt, a.State, a.TaskID, a.RespawnOf,
		a.FailureCode, a.CreatedAt, a.UpdatedAt)
	if err != nil {
		return err
	}
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_gate_metrics(item_id,rounds,counter_cycle,counter_digest)
      VALUES (?,1,?,?) ON CONFLICT(item_id) DO UPDATE SET rounds=rounds+1`,
		round.ItemID, round.Cycle, round.Acceptance.Digest)
	if err == nil {
		t.wrote += 3
	}
	return err
}

func scanWorkGateRound(sc scanner) (contract.WorkGateRound, error) {
	var out contract.WorkGateRound
	var candidate, result string
	var finished sql.NullInt64
	err := sc.Scan(&out.ID, &out.ItemID, &out.Cycle, &out.Acceptance.Criteria, &out.Acceptance.Version,
		&out.Acceptance.Digest, &candidate, &out.CheckerPersona, &out.State, &result, &out.StaleReason,
		&out.CreatedAt, &out.UpdatedAt, &finished)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal([]byte(candidate), &out.Candidate); err != nil {
		return out, err
	}
	if result != "" {
		decoded, err := contract.DecodeWorkGateResult([]byte(result))
		if err != nil {
			return out, err
		}
		out.Result = &decoded
	}
	if finished.Valid {
		out.FinishedAt = finished.Int64
	}
	return out, nil
}

const workGateRoundColumns = `id,item_id,cycle,criteria,criteria_version,criteria_digest,candidate,
  checker_persona,state,result,stale_reason,created_at,updated_at,finished_at`

func scanWorkGateAttempt(sc scanner) (contract.WorkGateAttempt, error) {
	var out contract.WorkGateAttempt
	var finished sql.NullInt64
	err := sc.Scan(&out.ID, &out.RoundID, &out.Attempt, &out.State, &out.TaskID, &out.RespawnOf,
		&out.FailureCode, &out.NextRetryAt, &out.CreatedAt, &out.UpdatedAt, &finished)
	if finished.Valid {
		out.FinishedAt = finished.Int64
	}
	return out, err
}

const workGateAttemptColumns = `id,round_id,attempt,state,task_id,respawn_of,failure_code,
  next_retry_at,created_at,updated_at,finished_at`

func (t *GateTx) WorkGateRound(id string) (contract.WorkGateRound, error) {
	round, err := scanWorkGateRound(t.tx.QueryRowContext(t.ctx, `SELECT `+workGateRoundColumns+`
    FROM work_v2_gate_rounds WHERE id=?`, id))
	if err == sql.ErrNoRows {
		return round, ErrNoWorkGateRound
	}
	if err != nil {
		return round, err
	}
	rows, err := t.tx.QueryContext(t.ctx, `SELECT `+workGateAttemptColumns+`
    FROM work_v2_gate_attempts WHERE round_id=? ORDER BY attempt,id`, id)
	if err != nil {
		return round, err
	}
	defer rows.Close()
	for rows.Next() {
		a, err := scanWorkGateAttempt(rows)
		if err != nil {
			return round, err
		}
		round.Attempts = append(round.Attempts, a)
	}
	return round, rows.Err()
}

func (s *GateStore) WorkGateRound(ctx context.Context, id string) (contract.WorkGateRound, error) {
	var out contract.WorkGateRound
	err := (&ItemStore{s.repository}).WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		var err error
		out, err = tx.Gates().WorkGateRound(id)
		return err
	})
	return out, err
}

// DueWorkGateAttempts is a stable, future-excluding pass ordered so one row
// with a deferred retry cannot starve later runnable work.
func (s *GateStore) DueWorkGateAttempts(ctx context.Context, now time.Time, limit int) ([]WorkGateDue, error) {
	if limit <= 0 || limit > contract.WorkGateDueRowsPerPassLimit {
		return nil, fmt.Errorf("verification due limit must be 1..%d", contract.WorkGateDueRowsPerPassLimit)
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT `+workGateAttemptColumns+`
    FROM work_v2_gate_attempts WHERE state IN ('queued','dispatching','running')
      AND (next_retry_at=0 OR next_retry_at<=?) ORDER BY next_retry_at,created_at,id LIMIT ?`, now.Unix(), limit)
	if err != nil {
		return nil, err
	}
	attempts := []contract.WorkGateAttempt{}
	for rows.Next() {
		a, err := scanWorkGateAttempt(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		attempts = append(attempts, a)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	out := make([]WorkGateDue, 0, len(attempts))
	for _, a := range attempts {
		var baseCommit string
		r, err := scanWorkGateRound(s.base.Reader().QueryRowContext(ctx, `SELECT `+workGateRoundColumns+`
      FROM work_v2_gate_rounds WHERE id=?`, a.RoundID))
		if err != nil {
			return nil, err
		}
		r.Attempts = []contract.WorkGateAttempt{a}
		if err := s.base.Reader().QueryRowContext(ctx, `SELECT base_commit FROM work_v2_gate_rounds WHERE id=?`, a.RoundID).Scan(&baseCommit); err != nil {
			return nil, err
		}
		out = append(out, WorkGateDue{Round: r, Attempt: a, BaseCommit: baseCommit})
	}
	return out, nil
}

func (t *GateTx) SetWorkGateAttempt(roundID, attemptID string, state contract.WorkGateAttemptState,
	taskID, respawnOf, failure string, nextRetry time.Time, at time.Time) error {
	finished := any(nil)
	if state == contract.WorkGateAttemptStateSucceeded || state == contract.WorkGateAttemptStateFailed ||
		state == contract.WorkGateAttemptStateTimedOut || state == contract.WorkGateAttemptStateStale {
		finished = at.Unix()
	}
	res, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_gate_attempts SET state=?,task_id=?,respawn_of=?,
      failure_code=?,next_retry_at=?,updated_at=?,finished_at=? WHERE id=? AND round_id=?`, state, taskID,
		respawnOf, failure, gateUnix(nextRetry), at.Unix(), finished, attemptID, roundID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	roundState := contract.WorkGateRoundStateRunning
	if state == contract.WorkGateAttemptStateQueued {
		roundState = contract.WorkGateRoundStateQueued
	} else if state == contract.WorkGateAttemptStateDispatching {
		roundState = contract.WorkGateRoundStateDispatching
	}
	_, err = t.tx.ExecContext(t.ctx, `UPDATE work_v2_gate_rounds SET state=?,updated_at=?
      WHERE id=? AND state IN ('queued','dispatching','running')`, roundState, at.Unix(), roundID)
	if err == nil {
		t.wrote += 2
	}
	return err
}

func gateUnix(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.Unix()
}

func (t *GateTx) AddWorkGateAttempt(roundID, attemptID, taskID, respawnOf string,
	state contract.WorkGateAttemptState, at time.Time) error {
	var count int64
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM work_v2_gate_attempts WHERE round_id=?`, roundID).Scan(&count); err != nil {
		return err
	}
	if count >= contract.WorkGateTasksPerRoundLimit {
		return ErrWorkGateRoundsFull
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_gate_attempts
      (id,round_id,attempt,state,task_id,respawn_of,next_retry_at,created_at,updated_at)
      VALUES (?,?,1,?,?,?,0,?,?)`, attemptID, roundID, state, taskID, respawnOf, at.Unix(), at.Unix())
	if err == nil {
		t.wrote++
	}
	return err
}

func (t *GateTx) CompleteWorkGateRound(round contract.WorkGateRound, result contract.WorkGateResult,
	authorization *WorkGateAuthorization, at time.Time) error {
	res, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_gate_rounds SET state='complete',result=?,updated_at=?,finished_at=?
    WHERE id=? AND state IN ('queued','dispatching','running')`, encodeGate(result), at.Unix(), at.Unix(), round.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	if authorization != nil {
		_, err = t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_gate_authorizations
      (item_id,round_id,cycle,criteria_version,criteria_digest,candidate_commit,candidate_tree,kind,actor,reason,created_at)
      VALUES (?,?,?,?,?,?,?,?,?,?,?)`, authorization.ItemID, authorization.RoundID, authorization.Cycle,
			authorization.CriteriaVersion, authorization.CriteriaDigest, authorization.CandidateCommit,
			authorization.CandidateTree, authorization.Kind, authorization.Actor, authorization.Reason, at.Unix())
		if err != nil {
			return err
		}
		t.wrote++
	}
	t.wrote++
	return nil
}

func (t *GateTx) FinishWorkGateAttemptAndRound(roundID, attemptID, failure string,
	state contract.WorkGateRoundState, at time.Time) error {
	if state != contract.WorkGateRoundStateStale && state != contract.WorkGateRoundStateTechnicalFailure {
		return fmt.Errorf("unsupported terminal verification round state %q", state)
	}
	attemptState := contract.WorkGateAttemptStateFailed
	if state == contract.WorkGateRoundStateStale {
		attemptState = contract.WorkGateAttemptStateStale
	}
	if _, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_gate_attempts SET state=?,failure_code=?,updated_at=?,finished_at=?
      WHERE id=? AND round_id=? AND state IN ('queued','dispatching','running')`, attemptState, failure,
		at.Unix(), at.Unix(), attemptID, roundID); err != nil {
		return err
	}
	res, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_gate_rounds SET state=?,stale_reason=?,updated_at=?,finished_at=?
      WHERE id=? AND state IN ('queued','dispatching','running')`, state, failure, at.Unix(), at.Unix(), roundID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	t.wrote += 2
	return nil
}

func (t *GateTx) CreateWorkGateEscalation(row WorkGateEscalationRecord) error {
	candidate := ""
	if row.Candidate != nil {
		candidate = encodeGate(row.Candidate)
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_gate_escalations
      (id,item_id,round_id,kind,state,reason,candidate,consecutive_failures,parent_owner,waiting_since,
       owner_offline_since,promoted_at,resolution,resolution_reason,resolved_at,notification_state,created_at,updated_at)
      VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, row.ID, row.ItemID, row.RoundID, row.Kind, row.State,
		row.Reason, candidate, row.ConsecutiveFailures, row.ParentOwner, row.WaitingSince,
		row.OwnerOfflineSince, row.PromotedAt, row.Resolution, row.ResolutionReason, row.ResolvedAt,
		row.NotificationState, row.CreatedAt, row.UpdatedAt)
	if err == nil {
		t.wrote++
	}
	return err
}

func scanWorkGateEscalation(sc scanner) (WorkGateEscalationRecord, error) {
	var out WorkGateEscalationRecord
	var candidate string
	err := sc.Scan(&out.ID, &out.ItemID, &out.RoundID, &out.Kind, &out.State, &out.Reason, &candidate,
		&out.ConsecutiveFailures, &out.ParentOwner, &out.WaitingSince, &out.OwnerOfflineSince,
		&out.PromotedAt, &out.Resolution, &out.ResolutionReason, &out.ResolvedAt,
		&out.NotificationState, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return out, err
	}
	if candidate != "" {
		var value contract.WorkGateCandidateReceipt
		if err := json.Unmarshal([]byte(candidate), &value); err != nil {
			return out, err
		}
		out.Candidate = &value
	}
	return out, nil
}

const workGateEscalationColumns = `id,item_id,round_id,kind,state,reason,candidate,consecutive_failures,
  parent_owner,waiting_since,owner_offline_since,promoted_at,resolution,resolution_reason,resolved_at,
  notification_state,created_at,updated_at`

func (t *GateTx) OpenWorkGateEscalation(itemID string) (WorkGateEscalationRecord, error) {
	return scanWorkGateEscalation(t.tx.QueryRowContext(t.ctx, `SELECT `+workGateEscalationColumns+`
    FROM work_v2_gate_escalations WHERE item_id=? AND state<>'resolved'`, itemID))
}

func (s *GateStore) OpenWorkGateEscalations(ctx context.Context) ([]WorkGateEscalationRecord, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT `+workGateEscalationColumns+`
    FROM work_v2_gate_escalations WHERE state<>'resolved' ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkGateEscalationRecord{}
	for rows.Next() {
		row, err := scanWorkGateEscalation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (t *GateTx) SetWorkGateEscalationRouting(id string, state contract.WorkGateEscalationState,
	offlineSince, promotedAt int64, notificationState string, at time.Time) error {
	res, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_gate_escalations SET state=?,owner_offline_since=?,
      promoted_at=?,notification_state=?,updated_at=? WHERE id=? AND state<>'resolved'`, state,
		offlineSince, promotedAt, notificationState, at.Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	t.wrote++
	return nil
}

func (t *GateTx) ResolveWorkGateEscalation(id string, action contract.WorkGateDecisionAction,
	reason string, at time.Time) error {
	res, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_gate_escalations SET state='resolved',resolution=?,
      resolution_reason=?,resolved_at=?,updated_at=? WHERE id=? AND state<>'resolved'`, action, reason,
		at.Unix(), at.Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	t.wrote++
	return nil
}

func (t *GateTx) ReassignWorkGateOwner(item work.ItemV2, assignmentID, target, actor string, at time.Time) error {
	if _, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_assignments SET state='released',released_at=?,updated_at=?
      WHERE work_id=? AND state='active'`, at.Unix(), at.Unix(), item.ID); err != nil {
		return err
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_assignments
      (id,work_id,mode,session_id,state,human_actor,created_at,updated_at,gate_previewed,planning_gate,verify_gate,
       cycle_base_commit)
      VALUES (?,?,'existing_session',?,'active',?,?,?,1,?,?,?)`, assignmentID, item.ID, target, actor,
		at.Unix(), at.Unix(), item.PlanningGate, item.VerifyGate, item.CycleBaseCommit)
	if err == nil {
		t.wrote += 2
	}
	return err
}

func (t *GateTx) ReleaseWorkGateOwner(itemID string, at time.Time) error {
	_, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_assignments SET state='released',released_at=?,updated_at=?
    WHERE work_id=? AND state='active'`, at.Unix(), at.Unix(), itemID)
	if err == nil {
		t.wrote++
	}
	return err
}

func (t *GateTx) WorkGateAuthorization(item work.ItemV2) (WorkGateAuthorization, error) {
	var out WorkGateAuthorization
	var created int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT item_id,round_id,cycle,criteria_version,criteria_digest,
      candidate_commit,candidate_tree,kind,actor,reason,created_at FROM work_v2_gate_authorizations a
      WHERE a.item_id=? AND a.cycle=? AND a.criteria_version=? AND a.criteria_digest=? AND a.invalidated_at IS NULL
        AND EXISTS (SELECT 1 FROM work_v2_gate_rounds r WHERE r.id=a.round_id AND r.item_id=a.item_id
          AND r.cycle=a.cycle AND r.criteria_version=a.criteria_version AND r.criteria_digest=a.criteria_digest
          AND json_extract(r.candidate,'$.commit')=a.candidate_commit AND json_extract(r.candidate,'$.tree')=a.candidate_tree)
      ORDER BY a.id DESC LIMIT 1`, item.ID, item.Cycle, item.AcceptanceVersion, item.AcceptanceDigest).Scan(
		&out.ItemID, &out.RoundID, &out.Cycle, &out.CriteriaVersion, &out.CriteriaDigest,
		&out.CandidateCommit, &out.CandidateTree, &out.Kind, &out.Actor, &out.Reason, &created)
	if err != nil {
		return out, err
	}
	out.CreatedAt = time.Unix(created, 0)
	return out, nil
}

// WorkGateCompactDetails is the Board-card gate read. It uses a fixed number
// of bounded queries for the entire page and never reads claim evidence,
// acceptance text, attempts, or round history.
func (s *GateStore) WorkGateCompactDetails(ctx context.Context, items []work.ItemV2) (map[string]contract.WorkGateCompactRead, error) {
	out := make(map[string]contract.WorkGateCompactRead, len(items))
	if len(items) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
		out[item.ID] = contract.WorkGateCompactRead{PlanningGate: item.PlanningGate,
			VerifyGate: item.VerifyGate, GateSnapshotCycle: item.GateSnapshotCycle}
	}
	rawIDs, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	list := string(rawIDs)

	metrics, err := s.base.Reader().QueryContext(ctx, `SELECT item_id,rounds,fails,findings,overrides
    FROM work_v2_gate_metrics WHERE item_id IN (SELECT value FROM json_each(?))`, list)
	if err != nil {
		return nil, err
	}
	for metrics.Next() {
		var itemID string
		var value contract.WorkGateMetrics
		if err := metrics.Scan(&itemID, &value.Rounds, &value.Fails, &value.Findings, &value.Overrides); err != nil {
			metrics.Close()
			return nil, err
		}
		compact := out[itemID]
		compact.Metrics = value
		out[itemID] = compact
	}
	if err := metrics.Err(); err != nil {
		metrics.Close()
		return nil, err
	}
	if err := metrics.Close(); err != nil {
		return nil, err
	}

	rounds, err := s.base.Reader().QueryContext(ctx, `SELECT r.id,r.item_id,r.state,json_extract(r.candidate,'$.commit'),
      r.criteria_digest,r.created_at,COALESCE(r.finished_at,0),
      CASE WHEN json_valid(r.result) THEN COALESCE(json_extract(r.result,'$.verdict'),'') ELSE '' END
    FROM work_v2_gate_rounds r WHERE r.item_id IN (SELECT value FROM json_each(?))
      AND r.id=(SELECT newer.id FROM work_v2_gate_rounds newer WHERE newer.item_id=r.item_id
        ORDER BY newer.created_at DESC,newer.id DESC LIMIT 1)`, list)
	if err != nil {
		return nil, err
	}
	for rounds.Next() {
		var itemID, state, verdict string
		var value contract.WorkGateRoundSummary
		if err := rounds.Scan(&value.ID, &itemID, &state, &value.CandidateCommit, &value.CriteriaDigest,
			&value.CreatedAt, &value.FinishedAt, &verdict); err != nil {
			rounds.Close()
			return nil, err
		}
		value.State, value.Verdict = contract.WorkGateRoundState(state), contract.WorkGateVerdict(verdict)
		compact := out[itemID]
		compact.LatestRound = &value
		out[itemID] = compact
	}
	if err := rounds.Err(); err != nil {
		rounds.Close()
		return nil, err
	}
	if err := rounds.Close(); err != nil {
		return nil, err
	}

	escalations, err := s.base.Reader().QueryContext(ctx, `SELECT `+workGateEscalationColumns+`
    FROM work_v2_gate_escalations WHERE item_id IN (SELECT value FROM json_each(?)) AND state<>'resolved'`, list)
	if err != nil {
		return nil, err
	}
	for escalations.Next() {
		row, err := scanWorkGateEscalation(escalations)
		if err != nil {
			escalations.Close()
			return nil, err
		}
		compact := out[row.ItemID]
		value := row.WorkGateEscalation
		compact.Escalation = &value
		out[row.ItemID] = compact
	}
	if err := escalations.Err(); err != nil {
		escalations.Close()
		return nil, err
	}
	if err := escalations.Close(); err != nil {
		return nil, err
	}

	authorizations, err := s.base.Reader().QueryContext(ctx, `SELECT a.item_id,a.kind,a.reason,a.created_at
    FROM work_v2_gate_authorizations a JOIN work_v2_items i ON i.id=a.item_id
    JOIN work_v2_gate_rounds r ON r.id=a.round_id AND r.item_id=a.item_id
    WHERE a.item_id IN (SELECT value FROM json_each(?)) AND a.invalidated_at IS NULL
      AND a.cycle=i.cycle AND a.criteria_version=i.acceptance_version AND a.criteria_digest=i.acceptance_digest
      AND r.cycle=a.cycle AND r.criteria_version=a.criteria_version AND r.criteria_digest=a.criteria_digest
      AND json_extract(r.candidate,'$.commit')=a.candidate_commit
      AND json_extract(r.candidate,'$.tree')=a.candidate_tree
      AND a.id=(SELECT MAX(newer.id) FROM work_v2_gate_authorizations newer
        WHERE newer.item_id=a.item_id AND newer.invalidated_at IS NULL)`, list)
	if err != nil {
		return nil, err
	}
	for authorizations.Next() {
		var itemID string
		var value contract.WorkGateAuthorizationSummary
		if err := authorizations.Scan(&itemID, &value.Kind, &value.Reason, &value.CreatedAt); err != nil {
			authorizations.Close()
			return nil, err
		}
		compact := out[itemID]
		compact.CurrentAuthorization = &value
		out[itemID] = compact
	}
	if err := authorizations.Err(); err != nil {
		authorizations.Close()
		return nil, err
	}
	if err := authorizations.Close(); err != nil {
		return nil, err
	}
	return out, nil
}

func (t *GateTx) AddWorkGateAuthorization(authorization WorkGateAuthorization, at time.Time) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_gate_authorizations
      (item_id,round_id,cycle,criteria_version,criteria_digest,candidate_commit,candidate_tree,kind,actor,reason,created_at)
      VALUES (?,?,?,?,?,?,?,?,?,?,?)`, authorization.ItemID, authorization.RoundID, authorization.Cycle,
		authorization.CriteriaVersion, authorization.CriteriaDigest, authorization.CandidateCommit,
		authorization.CandidateTree, authorization.Kind, authorization.Actor, authorization.Reason, at.Unix())
	if err != nil {
		return err
	}
	if authorization.Kind != "pass" {
		_, err = t.tx.ExecContext(t.ctx, `UPDATE work_v2_gate_metrics SET overrides=overrides+1 WHERE item_id=?`,
			authorization.ItemID)
	}
	if err == nil {
		t.wrote++
	}
	return err
}

// InvalidateWorkV2VerificationAuthorization stales authorization and rounds that no
// longer match the item cycle and acceptance criteria.
func (t *GateTx) InvalidateWorkV2VerificationAuthorization(prev, next work.ItemV2, reason string) error {
	now := next.UpdatedAt
	if now.IsZero() {
		now = time.Now().Truncate(time.Second)
	}
	if _, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_gate_authorizations
      SET invalidated_at=?,invalidated_reason=? WHERE item_id=? AND invalidated_at IS NULL`, now.Unix(), reason, prev.ID); err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_gate_rounds
      SET state='stale',stale_reason=?,updated_at=?,finished_at=COALESCE(finished_at,?)
      WHERE item_id=? AND state IN ('queued','dispatching','running','complete')
        AND (cycle<>? OR criteria_version<>? OR criteria_digest<>?)`, reason, now.Unix(), now.Unix(), prev.ID,
		next.Cycle, next.AcceptanceVersion, next.AcceptanceDigest); err != nil {
		return err
	}
	if prev.AcceptanceDigest != next.AcceptanceDigest || prev.Cycle != next.Cycle {
		if _, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_gate_metrics SET consecutive_fails=0,
        counter_cycle=?,counter_digest=? WHERE item_id=?`, next.Cycle, next.AcceptanceDigest, prev.ID); err != nil {
			return err
		}
	}
	t.wrote++
	return nil
}

func (t *GateTx) WorkGateMetrics(itemID string) (WorkGateMetrics, error) {
	var out WorkGateMetrics
	err := t.tx.QueryRowContext(t.ctx, `SELECT rounds,fails,findings,overrides,consecutive_fails,
      counter_cycle,counter_digest FROM work_v2_gate_metrics WHERE item_id=?`, itemID).Scan(
		&out.Rounds, &out.Fails, &out.Findings, &out.Overrides, &out.ConsecutiveFails,
		&out.CounterCycle, &out.CounterDigest)
	if err == sql.ErrNoRows {
		return out, nil
	}
	return out, err
}

func (t *GateTx) WorkGateCheckerPersona(item work.ItemV2) (string, error) {
	switch item.Kind {
	case work.KindIssue:
		return "code-reviewer", nil
	case work.KindEpic:
		return "reality-checker", nil
	case work.KindFeature, work.KindRefactor:
		var visual int64
		err := t.tx.QueryRowContext(t.ctx, `SELECT
        (SELECT COUNT(*) FROM work_v2_images WHERE work_id=?) +
        (SELECT COUNT(*) FROM work_v2_documents WHERE work_id=? AND role='design')`, item.ID, item.ID).Scan(&visual)
		if err != nil {
			return "", err
		}
		if visual > 0 {
			return "evidence-collector", nil
		}
		return "reality-checker", nil
	default:
		return "", fmt.Errorf("%s has no verification checker", item.Kind)
	}
}

func (t *GateTx) IncrementWorkGateFail(item work.ItemV2, findings int64) (int64, error) {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_gate_metrics
      (item_id,fails,findings,consecutive_fails,counter_cycle,counter_digest) VALUES (?,1,?,1,?,?)
      ON CONFLICT(item_id) DO UPDATE SET fails=fails+1,findings=findings+excluded.findings,
        consecutive_fails=CASE WHEN counter_cycle=excluded.counter_cycle AND counter_digest=excluded.counter_digest
          THEN consecutive_fails+1 ELSE 1 END,
        counter_cycle=excluded.counter_cycle,counter_digest=excluded.counter_digest`, item.ID, findings,
		item.Cycle, item.AcceptanceDigest)
	if err != nil {
		return 0, err
	}
	var count int64
	err = t.tx.QueryRowContext(t.ctx, `SELECT consecutive_fails FROM work_v2_gate_metrics WHERE item_id=?`, item.ID).Scan(&count)
	if err == nil {
		t.wrote++
	}
	return count, err
}

func (t *GateTx) ResetWorkGateFailures(item work.ItemV2) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_gate_metrics(item_id,counter_cycle,counter_digest)
    VALUES (?,?,?) ON CONFLICT(item_id) DO UPDATE SET consecutive_fails=0,counter_cycle=excluded.counter_cycle,
      counter_digest=excluded.counter_digest`, item.ID, item.Cycle, item.AcceptanceDigest)
	if err == nil {
		t.wrote++
	}
	return err
}

func (t *GateTx) AddWorkGateFeedback(row WorkGateFeedback) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_gate_feedback
      (id,item_id,round_id,session_id,body,state,created_at,updated_at) VALUES (?,?,?,?,?,'accepted',?,?)`,
		row.ID, row.ItemID, row.RoundID, row.SessionID, row.Body, row.CreatedAt.Unix(), row.UpdatedAt.Unix())
	if err == nil {
		t.wrote++
	}
	return err
}
