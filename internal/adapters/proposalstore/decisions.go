package proposalstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// ——— Decisions ———

const DecisionColumns = `id, session, COALESCE(work_id, ''), COALESCE(task_id, ''), project, question, options,
  default_option, blocking, state, COALESCE(answer, ''), COALESCE(answered_by, ''), COALESCE(answered_at, 0),
  created_at, due_at, push, COALESCE(pushed_at, 0), version`

func ScanDecision(sc ledger.Scanner) (work.Decision, error) {
	var d work.Decision
	var options, state, push string
	var blocking int
	var answered, created, due, pushed int64
	err := sc.Scan(&d.ID, &d.Session, &d.WorkID, &d.TaskID, &d.Project, &d.Question, &options, &d.Default,
		&blocking, &state, &d.Answer, &d.AnsweredBy, &answered, &created, &due, &push, &pushed, &d.Version)
	if err == sql.ErrNoRows {
		return work.Decision{}, ErrNoDecision
	}
	if err != nil {
		return work.Decision{}, err
	}
	if err := json.Unmarshal([]byte(options), &d.Options); err != nil {
		return work.Decision{}, err
	}
	d.Blocking, d.State, d.Push = blocking == 1, work.DecisionState(state), work.PushState(push)
	d.AnsweredAt, d.CreatedAt, d.DueAt, d.PushedAt = ledger.UnixOrZero(answered), time.Unix(created, 0),
		time.Unix(due, 0), ledger.UnixOrZero(pushed)
	return d, nil
}

// DecisionQuery is one page of decisions, newest first.
type DecisionQuery struct {
	State        work.DecisionState
	Session      string
	AfterCreated int64
	AfterID      string
	Limit        int
}

// Decisions reads one page of decisions, newest first.
func (s *ProposalStore) Decisions(ctx context.Context, q DecisionQuery) ([]work.Decision, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, err
	}
	query := `SELECT ` + DecisionColumns + ` FROM decisions WHERE 1 = 1`
	args := []any{}
	if q.State != "" {
		query += ` AND state = ?`
		args = append(args, string(q.State))
	}
	if q.Session != "" {
		query += ` AND session = ?`
		args = append(args, q.Session)
	}
	if q.AfterID != "" {
		query += ` AND (created_at < ? OR (created_at = ? AND id < ?))`
		args = append(args, q.AfterCreated, q.AfterCreated, q.AfterID)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, q.Limit)
	rows, err := s.base.Reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.Decision{}
	for rows.Next() {
		d, err := ScanDecision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DecisionRow reads one decision.
func (s *ProposalStore) DecisionRow(ctx context.Context, id string) (work.Decision, error) {
	if err := sqlitedb.Reading(); err != nil {
		return work.Decision{}, err
	}
	return ScanDecision(s.base.Reader().QueryRowContext(ctx, `SELECT `+DecisionColumns+` FROM decisions WHERE id = ?`, id))
}

// DecisionCounts is how many decisions are in each state.
func (s *ProposalStore) DecisionCounts(ctx context.Context) (map[work.DecisionState]int64, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, err
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT state, COUNT(*) FROM decisions GROUP BY state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[work.DecisionState]int64{}
	for rows.Next() {
		var state string
		var n int64
		if err := rows.Scan(&state, &n); err != nil {
			return nil, err
		}
		out[work.DecisionState(state)] = n
	}
	return out, rows.Err()
}

// DueDecisions is the ids of open decisions whose due has passed.
func (s *ProposalStore) DueDecisions(ctx context.Context, now time.Time) ([]string, error) {
	return s.ids(ctx, `SELECT id FROM decisions WHERE state = 'open' AND due_at <= ? ORDER BY due_at, id`, now.Unix())
}

// StalePushes is the ids of decisions whose push was recorded as pending
// before since and never given an outcome.
func (s *ProposalStore) StalePushes(ctx context.Context, since time.Time) ([]string, error) {
	return s.ids(ctx, `SELECT id FROM decisions WHERE push = 'pending' AND created_at < ? ORDER BY created_at, id`,
		since.Unix())
}

func (s *ProposalStore) ids(ctx context.Context, query string, args ...any) ([]string, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, err
	}
	rows, err := s.base.Reader().QueryContext(ctx, query, args...)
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
