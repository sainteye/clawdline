package workstore

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	domainledger "github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// Proposal reads one proposal as the transaction sees it.
func (t *WorkTx) Proposal(id string) (work.Proposal, error) {
	return proposalstore.ScanProposal(t.tx.QueryRowContext(t.ctx, `SELECT `+proposalstore.ProposalColumns+` FROM proposals WHERE id = ?`, id))
}

// PriorProposals reads every proposal of a line of work — by its work id, or
// by the dispatch it was made about — oldest first.
func (t *WorkTx) PriorProposals(workID, taskID string) ([]work.Proposal, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT `+proposalstore.ProposalColumns+` FROM proposals
		WHERE work_id = ? OR (? <> '' AND task_id = ?) ORDER BY created_at, id`, workID, taskID, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.Proposal{}
	for rows.Next() {
		p, err := proposalstore.ScanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// AskCounts is how many proposals the server let be asked in the
// conversation: by this session since turn, and by anybody since day.
func (t *WorkTx) AskCounts(session string, turn, day time.Time) (inTurn, inDay int, err error) {
	if !turn.IsZero() {
		if err = t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM proposals
			WHERE ask = 1 AND session = ? AND created_at >= ?`, session, turn.Unix()).Scan(&inTurn); err != nil {
			return 0, 0, err
		}
	}
	err = t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM proposals WHERE ask = 1 AND created_at >= ?`,
		day.Unix()).Scan(&inDay)
	return inTurn, inDay, err
}

// PutProposal writes a proposal. With prev nil it is new, and refused with
// ErrProposalsFull at limit pending; otherwise it is a compare-and-set against
// prev's version.
func (t *WorkTx) PutProposal(next work.Proposal, prev *work.Proposal, limit int64) error {
	signals, _ := json.Marshal(proposalstore.NonNilSignals(next.Signals))
	effects, _ := json.Marshal(proposalstore.NonNilEffects(next.Effects))
	ask := 0
	if next.Ask {
		ask = 1
	}
	var res sql.Result
	var err error
	if prev == nil {
		var pending int64
		if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM proposals WHERE state = 'pending'`).
			Scan(&pending); err != nil {
			return err
		}
		if limit > 0 && pending >= limit {
			return domainledger.ErrProposalsFull
		}
		res, err = t.tx.ExecContext(t.ctx, `INSERT INTO proposals (id, work_id, task_id, session, source, project,
			title, signals, effects, ask, ask_reason, channel, question, state, answer, answered_by, answered_at,
			created_at, expires_at, asked_inline_at, withdrawn_reason, withdrawn_at, resolution, resolution_evidence,
			resolved_by, resolved_at, version)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			next.ID, next.WorkID, ledger.EmptyOrNull(next.TaskID), next.Session, next.Source, next.Project, next.Title,
			string(signals), string(effects), ask, next.AskReason, string(next.Channel), next.Question,
			string(next.State), ledger.EmptyOrNull(string(next.Answer)), ledger.EmptyOrNull(next.AnsweredBy),
			ledger.ZeroOrUnix(next.AnsweredAt), next.CreatedAt.Unix(), next.ExpiresAt.Unix(), ledger.ZeroOrUnix(next.AskedInlineAt),
			ledger.EmptyOrNull(next.WithdrawnReason), ledger.ZeroOrUnix(next.WithdrawnAt), ledger.EmptyOrNull(next.Resolution),
			ledger.EmptyOrNull(next.ResolutionEvidence), ledger.EmptyOrNull(next.ResolvedBy), ledger.ZeroOrUnix(next.ResolvedAt))
	} else {
		res, err = t.tx.ExecContext(t.ctx, `UPDATE proposals SET state = ?, answer = ?, answered_by = ?,
			answered_at = ?, asked_inline_at = ?, withdrawn_reason = ?, withdrawn_at = ?, resolution = ?,
			resolution_evidence = ?, resolved_by = ?, resolved_at = ?, version = version + 1
			WHERE id = ? AND version = ?`,
			string(next.State), ledger.EmptyOrNull(string(next.Answer)), ledger.EmptyOrNull(next.AnsweredBy),
			ledger.ZeroOrUnix(next.AnsweredAt), ledger.ZeroOrUnix(next.AskedInlineAt), ledger.EmptyOrNull(next.WithdrawnReason),
			ledger.ZeroOrUnix(next.WithdrawnAt), ledger.EmptyOrNull(next.Resolution), ledger.EmptyOrNull(next.ResolutionEvidence),
			ledger.EmptyOrNull(next.ResolvedBy), ledger.ZeroOrUnix(next.ResolvedAt), next.ID, prev.Version)
	}
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrConflict
	}
	t.wrote++
	return nil
}

// BrokerTask reads one broker task as the transaction sees it.
func (t *WorkTx) BrokerTask(id string) (BrokerRow, error) {
	return ledger.ScanBroker(t.tx.QueryRowContext(t.ctx, `SELECT `+ledger.BrokerColumns+` FROM broker_tasks WHERE id = ?`, id))
}

// TodosOf reads the to-dos the given tasks left, as the transaction sees
// them.
func (t *WorkTx) TodosOf(tasks []string) ([]work.Todo, error) {
	out := []work.Todo{}
	if len(tasks) == 0 {
		return out, nil
	}
	args := make([]any, len(tasks))
	for i, v := range tasks {
		args[i] = v
	}
	rows, err := t.tx.QueryContext(t.ctx, `SELECT `+ledger.TodoColumns+` FROM todos WHERE task_id IN (`+
		strings.TrimSuffix(strings.Repeat("?,", len(tasks)), ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := ledger.ScanTodo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r.Todo)
	}
	return out, rows.Err()
}

// SubjectOf reads what the rules need of a pending proposal's subject, as the
// transaction sees it: whether the line is a work item now, and the to-dos on
// it. Both are the rows the proposal was made from.
func (t *WorkTx) SubjectOf(workID string) (work.SubjectFacts, error) {
	var f work.SubjectFacts
	if err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS (SELECT 1 FROM work WHERE id = ?)`, workID).
		Scan(&f.HasItem); err != nil {
		return work.SubjectFacts{}, err
	}
	rows, err := t.tx.QueryContext(t.ctx, `SELECT `+ledger.TodoColumns+` FROM todos WHERE work_id = ?`, workID)
	if err != nil {
		return work.SubjectFacts{}, err
	}
	defer rows.Close()
	f.Todos = []work.Todo{}
	for rows.Next() {
		r, err := ledger.ScanTodo(rows)
		if err != nil {
			return work.SubjectFacts{}, err
		}
		f.Todos = append(f.Todos, r.Todo)
	}
	return f, rows.Err()
}

// Decision reads one decision as the transaction sees it.
func (t *WorkTx) Decision(id string) (work.Decision, error) {
	return proposalstore.ScanDecision(t.tx.QueryRowContext(t.ctx, `SELECT `+proposalstore.DecisionColumns+` FROM decisions WHERE id = ?`, id))
}

// PushesSince is how many decisions were pushed at or after since.
func (t *WorkTx) PushesSince(since time.Time) (int, error) {
	var n int
	err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM decisions WHERE push = 'sent' AND pushed_at >= ?`,
		since.Unix()).Scan(&n)
	return n, err
}

// PutDecision writes a decision. With prev nil it is new, and refused with
// ErrDecisionsFull at limit open; otherwise it is a compare-and-set.
func (t *WorkTx) PutDecision(next work.Decision, prev *work.Decision, limit int64) error {
	var res sql.Result
	var err error
	if prev == nil {
		var open int64
		if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM decisions WHERE state = 'open'`).
			Scan(&open); err != nil {
			return err
		}
		if limit > 0 && open >= limit {
			return domainledger.ErrDecisionsFull
		}
		options, _ := json.Marshal(next.Options)
		blocking := 0
		if next.Blocking {
			blocking = 1
		}
		res, err = t.tx.ExecContext(t.ctx, `INSERT INTO decisions (id, session, work_id, task_id, project, question,
			options, default_option, blocking, state, answer, answered_by, answered_at, created_at, due_at, push,
			pushed_at, version) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			next.ID, next.Session, ledger.EmptyOrNull(next.WorkID), ledger.EmptyOrNull(next.TaskID), next.Project, next.Question,
			string(options), next.Default, blocking, string(next.State), ledger.EmptyOrNull(next.Answer),
			ledger.EmptyOrNull(next.AnsweredBy), ledger.ZeroOrUnix(next.AnsweredAt), next.CreatedAt.Unix(), next.DueAt.Unix(),
			string(next.Push), ledger.ZeroOrUnix(next.PushedAt))
	} else {
		res, err = t.tx.ExecContext(t.ctx, `UPDATE decisions SET state = ?, answer = ?, answered_by = ?,
			answered_at = ?, push = ?, pushed_at = ?, version = version + 1 WHERE id = ? AND version = ?`,
			string(next.State), ledger.EmptyOrNull(next.Answer), ledger.EmptyOrNull(next.AnsweredBy), ledger.ZeroOrUnix(next.AnsweredAt),
			string(next.Push), ledger.ZeroOrUnix(next.PushedAt), next.ID, prev.Version)
	}
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrConflict
	}
	t.wrote++
	return nil
}

// PutDigest writes a digest once: false when its key is already written.
// Past limit digests the oldest are let go in the same transaction.
func (t *WorkTx) PutDigest(d domainledger.DigestRow, limit int64) (bool, error) {
	res, err := t.tx.ExecContext(t.ctx, `INSERT INTO digests (key, kind, from_at, to_at, body, created_at)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(key) DO NOTHING`,
		d.Key, string(d.Kind), d.From.Unix(), d.To.Unix(), string(d.Body), d.CreatedAt.Unix())
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	t.wrote++
	if limit > 0 {
		if _, err := t.tx.ExecContext(t.ctx, `DELETE FROM digests WHERE key IN (
			SELECT key FROM digests ORDER BY created_at DESC, key DESC LIMIT -1 OFFSET ?)`, limit); err != nil {
			return false, err
		}
	}
	return true, nil
}
