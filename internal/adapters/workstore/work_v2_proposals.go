package workstore

import (
	"context"
	"database/sql"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"time"

	"github.com/sainteye/clawdline/internal/domain/work"
)

func scanProposalV2(sc scanner) (work.ProposalV2, error) {
	var p work.ProposalV2
	var created int64
	var resolved sql.NullInt64
	err := sc.Scan(&p.ID, &p.ProjectID, &p.ProjectPath, &p.Kind, &p.Title, &p.Description, &p.Reason,
		&p.SuggestedAcceptance, &p.SessionID, &p.SourceWorkID, &p.SourceTodoID, &p.State,
		&p.AcceptedWorkID, &created, &resolved, &p.Version)
	if err != nil {
		return p, err
	}
	p.CreatedAt = time.Unix(created, 0)
	if resolved.Valid {
		p.ResolvedAt = time.Unix(resolved.Int64, 0)
	}
	return p, nil
}

const proposalV2Columns = `id,project_id,project_path,kind,title,description,reason,suggested_acceptance,
session_id,source_work_id,source_todo_id,state,accepted_work_id,created_at,resolved_at,version`

func (t *ProposalTx) CreateProposal(p work.ProposalV2) error {
	var n int64
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM work_v2_proposals p WHERE state='pending' AND NOT EXISTS (SELECT 1 FROM discovery_findings f WHERE f.proposal_id=p.id)`).Scan(&n); err != nil {
		return err
	}
	if n >= t.s.policy.Proposals {
		return ledger.ErrWorkV2ProposalsFull
	}
	return t.insertProposal(p)
}

func (t *ProposalTx) insertProposal(p work.ProposalV2) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_proposals
    (id,project_id,project_path,kind,title,description,reason,suggested_acceptance,session_id,source_work_id,source_todo_id,state,accepted_work_id,created_at,version)
    VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,1)`, p.ID, p.ProjectID, p.ProjectPath, p.Kind, p.Title, p.Description,
		p.Reason, p.SuggestedAcceptance, p.SessionID, p.SourceWorkID, p.SourceTodoID, p.State, p.AcceptedWorkID, p.CreatedAt.Unix())
	if err == nil {
		t.wrote++
	}
	return err
}

func (t *ProposalTx) Proposal(id string) (work.ProposalV2, error) {
	return scanProposalV2(t.tx.QueryRowContext(t.ctx, `SELECT `+proposalV2Columns+` FROM work_v2_proposals WHERE id=?`, id))
}

func (t *ProposalTx) ResolveProposal(prev work.ProposalV2, state, accepted string, at time.Time) error {
	res, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_proposals SET state=?,accepted_work_id=?,resolved_at=?,version=version+1 WHERE id=? AND version=?`,
		state, accepted, at.Unix(), prev.ID, prev.Version)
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

func (s *GateStore) WorkV2Proposals(ctx context.Context, state string, limit int) ([]work.ProposalV2, bool, error) {
	query := `SELECT ` + proposalV2Columns + ` FROM work_v2_proposals p WHERE NOT EXISTS (SELECT 1 FROM discovery_findings f WHERE f.proposal_id=p.id)`
	args := []any{}
	if state != "" {
		query += ` AND state=?`
		args = append(args, state)
	}
	query += ` ORDER BY created_at,id LIMIT ?`
	args = append(args, limit+1)
	rows, err := s.base.Reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []work.ProposalV2{}
	for rows.Next() {
		p, err := scanProposalV2(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	truncated := len(out) > limit
	if truncated {
		out = out[:limit]
	}
	return out, truncated, nil
}
