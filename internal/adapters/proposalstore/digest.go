package proposalstore

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// ——— Digests ———

// DigestRow is one digest as stored.
type DigestRow struct {
	Key       string
	Kind      work.DigestKind
	From      time.Time
	To        time.Time
	Body      json.RawMessage
	CreatedAt time.Time
}

// HasDigest says a digest's key is already written.
func (s *ProposalStore) HasDigest(ctx context.Context, key string) (bool, error) {
	if err := sqlitedb.Reading(); err != nil {
		return false, err
	}
	var n int
	err := s.base.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM digests WHERE key = ?`, key).Scan(&n)
	return n > 0, err
}

// Digests reads one page of digests of a kind (every kind when empty), newest
// first, whose window began before beforeFrom (every one when it is zero).
func (s *ProposalStore) Digests(ctx context.Context, kind work.DigestKind, beforeFrom int64, limit int) ([]DigestRow, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, err
	}
	query := `SELECT key, kind, from_at, to_at, body, created_at FROM digests WHERE 1 = 1`
	args := []any{}
	if kind != "" {
		query += ` AND kind = ?`
		args = append(args, string(kind))
	}
	if beforeFrom > 0 {
		query += ` AND from_at < ?`
		args = append(args, beforeFrom)
	}
	query += ` ORDER BY from_at DESC, key DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.base.Reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DigestRow{}
	for rows.Next() {
		var d DigestRow
		var kind, body string
		var from, to, created int64
		if err := rows.Scan(&d.Key, &kind, &from, &to, &body, &created); err != nil {
			return nil, err
		}
		d.Kind, d.From, d.To, d.CreatedAt = work.DigestKind(kind), time.Unix(from, 0), time.Unix(to, 0),
			time.Unix(created, 0)
		d.Body = json.RawMessage(body)
		out = append(out, d)
	}
	return out, rows.Err()
}

// DigestCount is how many digests are kept: the register's `work.digests`.
func (s *ProposalStore) DigestCount(ctx context.Context) (int64, error) {
	if err := sqlitedb.Reading(); err != nil {
		return 0, err
	}
	var n int64
	err := s.base.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM digests`).Scan(&n)
	return n, err
}

// DigestMove is one move in a digest's window, with the item's title.
type DigestMove struct {
	ledger.WorkMove
	Title string
}

// MovesBetween reads the moves made in [from, to), oldest first, at most
// limit; the second answer is how many there were in all.
func (s *ProposalStore) MovesBetween(ctx context.Context, from, to time.Time, limit int) ([]DigestMove, int, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, 0, err
	}
	var total int
	if err := s.base.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM moves WHERE at >= ? AND at < ?`,
		from.Unix(), to.Unix()).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT m.seq, m.work_id, m.from_s, m.to_s, m.state, m.trigger, m.actor,
		m.evidence, m.at, w.title FROM moves m JOIN work w ON w.id = m.work_id
		WHERE m.at >= ? AND m.at < ? ORDER BY m.seq LIMIT ?`, from.Unix(), to.Unix(), limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []DigestMove{}
	for rows.Next() {
		var m DigestMove
		var fromS, toS, state, evidence string
		var at int64
		if err := rows.Scan(&m.Seq, &m.WorkID, &fromS, &toS, &state, &m.Trigger, &m.Actor, &evidence, &at,
			&m.Title); err != nil {
			return nil, 0, err
		}
		m.From, m.To, m.State = work.Place(fromS), work.Place(toS), work.ItemState(state)
		m.Evidence, m.At = json.RawMessage(evidence), time.Unix(at, 0)
		out = append(out, m)
	}
	return out, total, rows.Err()
}

// ProposalsClosedBetween reads the proposals that expired, or were answered,
// in [from, to), at most limit.
func (s *ProposalStore) ProposalsClosedBetween(ctx context.Context, state work.ProposalState, from, to time.Time,
	limit int) ([]work.Proposal, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, err
	}
	column := "answered_at"
	switch state {
	case work.ProposalExpired:
		column = "expires_at"
	case work.ProposalWithdrawn:
		column = "withdrawn_at"
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT `+ProposalColumns+` FROM proposals WHERE state = ? AND `+column+
		` >= ? AND `+column+` < ? ORDER BY `+column+`, id LIMIT ?`, string(state), from.Unix(), to.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.Proposal{}
	for rows.Next() {
		p, err := ScanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DecisionsClosedBetween reads the decisions in state closed in [from, to).
func (s *ProposalStore) DecisionsClosedBetween(ctx context.Context, state work.DecisionState, from, to time.Time,
	limit int) ([]work.Decision, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, err
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT `+DecisionColumns+` FROM decisions WHERE state = ?
		AND answered_at >= ? AND answered_at < ? ORDER BY answered_at, id LIMIT ?`,
		string(state), from.Unix(), to.Unix(), limit)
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

// HandedOffTodos is how many to-dos are owed by a session that is gone and
// nobody has taken: §6's "N to-dos have no one".
func (s *ProposalStore) HandedOffTodos(ctx context.Context) (int64, error) {
	if err := sqlitedb.Reading(); err != nil {
		return 0, err
	}
	var n int64
	err := s.base.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM todos WHERE state = 'handed_off'`).Scan(&n)
	return n, err
}

// StaleBacklog reads planned Backlog items nobody has looked at since
// before, oldest first, at most limit.
func (s *ProposalStore) StaleBacklog(ctx context.Context, before time.Time, limit int) ([]work.Item, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, err
	}
	return ledger.QueryWork(ctx, s.base.Reader(), `SELECT `+ledger.WorkColumns+ledger.WorkFrom+` WHERE k.state = 'planned'
		AND MAX(COALESCE(k.reviewed_at, 0), w.placed_at) < ? ORDER BY w.placed_at, w.id LIMIT ?`,
		before.Unix(), limit)
}
