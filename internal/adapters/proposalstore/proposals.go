package proposalstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// The last index is on the board's move log and is the digest's: a day's
// moves are read by their time, and without it that read is every move ever
// made.

// ProposalOpenLimit is the most proposals that may wait for a person at once:
// the register's `proposals.open`. At it a new proposal is refused, and the
// work it was about stays with its to-dos — the answer a person who never
// saw it would have got anyway.
const ProposalOpenLimit = 500

// DecisionOpenLimit is the most decisions that may wait for a person at
// once: the register's `decisions.open`. At it a new decision is refused in
// the answer to the session that asked; none already asked is let go.
const DecisionOpenLimit = 256

// DigestKeepLimit is how many digests are kept: about two years of daily and
// weekly ones. Past it the oldest is let go in the transaction that writes
// the newest; every fact a digest summarised is still in `moves`, the
// proposals and the decisions.
const DigestKeepLimit = 800

// ErrNoProposal and ErrNoDecision are "no row has that id", distinct from a
// read that failed.
var (
	ErrNoProposal = errors.New("no such proposal")
	ErrNoDecision = errors.New("no such decision")
	// ErrProposalsFull and ErrDecisionsFull are a new row refused at its
	// register row's limit.
	ErrProposalsFull = errors.New("proposals full")
	ErrDecisionsFull = errors.New("decisions full")
)

// ——— Proposals ———

const ProposalColumns = `id, work_id, COALESCE(task_id, ''), session, source, project, title, signals, effects,
  ask, ask_reason, channel, question, state, COALESCE(answer, ''), COALESCE(answered_by, ''),
  COALESCE(answered_at, 0), created_at, expires_at, COALESCE(asked_inline_at, 0),
  COALESCE(withdrawn_reason, ''), COALESCE(withdrawn_at, 0), COALESCE(resolution, ''),
  COALESCE(resolution_evidence, ''), COALESCE(resolved_by, ''), COALESCE(resolved_at, 0), version`

func ScanProposal(sc ledger.Scanner) (work.Proposal, error) {
	var p work.Proposal
	var signals, effects, channel, state, answer string
	var ask int
	var answered, created, expires, asked, withdrawn, resolved int64
	err := sc.Scan(&p.ID, &p.WorkID, &p.TaskID, &p.Session, &p.Source, &p.Project, &p.Title, &signals, &effects,
		&ask, &p.AskReason, &channel, &p.Question, &state, &answer, &p.AnsweredBy, &answered, &created, &expires,
		&asked, &p.WithdrawnReason, &withdrawn, &p.Resolution, &p.ResolutionEvidence, &p.ResolvedBy, &resolved,
		&p.Version)
	if err == sql.ErrNoRows {
		return work.Proposal{}, ErrNoProposal
	}
	if err != nil {
		return work.Proposal{}, err
	}
	p.Signals, p.Effects = []work.Signal{}, []work.Effect{}
	if err := json.Unmarshal([]byte(signals), &p.Signals); err != nil {
		return work.Proposal{}, err
	}
	if err := json.Unmarshal([]byte(effects), &p.Effects); err != nil {
		return work.Proposal{}, err
	}
	p.Ask, p.Channel, p.State, p.Answer = ask == 1, work.Channel(channel), work.ProposalState(state), work.Answer(answer)
	p.AnsweredAt, p.CreatedAt, p.ExpiresAt, p.AskedInlineAt = ledger.UnixOrZero(answered), time.Unix(created, 0),
		time.Unix(expires, 0), ledger.UnixOrZero(asked)
	p.WithdrawnAt = ledger.UnixOrZero(withdrawn)
	p.ResolvedAt = ledger.UnixOrZero(resolved)
	return p, nil
}

func NonNilSignals(v []work.Signal) []work.Signal {
	if v == nil {
		return []work.Signal{}
	}
	return v
}

func NonNilEffects(v []work.Effect) []work.Effect {
	if v == nil {
		return []work.Effect{}
	}
	return v
}

// ProposalQuery is one page of proposals, newest first.
type ProposalQuery struct {
	// State narrows the page; empty is every state.
	State   work.ProposalState
	Project string
	Session string
	// AfterCreated and AfterID are the last row of the page before.
	AfterCreated int64
	AfterID      string
	Limit        int
}

// Proposals reads one page of proposals, newest first.
func (s *ProposalStore) Proposals(ctx context.Context, q ProposalQuery) ([]work.Proposal, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, err
	}
	query := `SELECT ` + ProposalColumns + ` FROM proposals WHERE 1 = 1`
	args := []any{}
	if q.State != "" {
		query += ` AND state = ?`
		args = append(args, string(q.State))
	}
	if q.Project != "" {
		query += ` AND project = ?`
		args = append(args, q.Project)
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

// ProposalRow reads one proposal.
func (s *ProposalStore) ProposalRow(ctx context.Context, id string) (work.Proposal, error) {
	if err := sqlitedb.Reading(); err != nil {
		return work.Proposal{}, err
	}
	return ScanProposal(s.base.Reader().QueryRowContext(ctx, `SELECT `+ProposalColumns+` FROM proposals WHERE id = ?`, id))
}

// ProposalTally is what /v1/diagnostics says about proposals, counted from
// the rows — durable, and the same numbers after a restart.
type ProposalTally struct {
	// AskTrue is the proposals the server let be asked in the conversation;
	// AskFalse the ones it put in the "to confirm" area.
	AskTrue  int64
	AskFalse int64
	// AskedInline is the proposals a session reported asking in the
	// conversation, and Unprompted those of them the server had said not to
	// ask: a briefing not followed.
	AskedInline int64
	Unprompted  int64
	// ByState is every proposal by its state.
	ByState map[work.ProposalState]int64
	// OldestPending is when the proposal waiting longest was made.
	OldestPending time.Time
}

// ProposalTally counts every proposal.
func (s *ProposalStore) ProposalTally(ctx context.Context) (ProposalTally, error) {
	if err := sqlitedb.Reading(); err != nil {
		return ProposalTally{}, err
	}
	out := ProposalTally{ByState: map[work.ProposalState]int64{}}
	var oldest sql.NullInt64
	if err := s.base.Reader().QueryRowContext(ctx, `SELECT
		COALESCE(SUM(ask = 1), 0), COALESCE(SUM(ask = 0), 0),
		COALESCE(SUM(asked_inline_at IS NOT NULL), 0),
		COALESCE(SUM(asked_inline_at IS NOT NULL AND ask = 0), 0),
		(SELECT MIN(created_at) FROM proposals WHERE state = 'pending')
		FROM proposals`).Scan(&out.AskTrue, &out.AskFalse, &out.AskedInline, &out.Unprompted, &oldest); err != nil {
		return ProposalTally{}, err
	}
	if oldest.Valid {
		out.OldestPending = time.Unix(oldest.Int64, 0)
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT state, COUNT(*) FROM proposals GROUP BY state`)
	if err != nil {
		return ProposalTally{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var n int64
		if err := rows.Scan(&state, &n); err != nil {
			return ProposalTally{}, err
		}
		out.ByState[work.ProposalState(state)] = n
	}
	return out, rows.Err()
}

// UnproposedLine is a named line of work the rules may propose: a work id an
// owed to-do carries, with no work item and no proposal yet, and one of its
// to-dos to speak for it.
type UnproposedLine struct {
	WorkID  string
	Task    string
	Owner   string
	Title   string
	Project string
}

// UnproposedLines reads every named line of work with an owed to-do, no work
// item and no proposal still standing, at most limit. Its cost is the to-dos
// still owed.
//
// A withdrawn proposal does not stand in the way. It is the server's own
// statement that the question stopped being one, not a person's answer and
// not a lapse (work.WithdrawProposal, GateProposal) — a line withdrawn today
// because a dispatch alone is not worth asking about is asked about once it
// has been owed for a day, which is the signal that made it worth asking.
func (s *ProposalStore) UnproposedLines(ctx context.Context, limit int) ([]UnproposedLine, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, err
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT t.work_id, MIN(t.task_id), MIN(t.owner_session), MIN(t.title),
		MIN(t.project) FROM todos t
		WHERE t.state IN ('open','handed_off') AND t.work_id IS NOT NULL AND t.task_id IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM work w WHERE w.id = t.work_id)
		  AND NOT EXISTS (SELECT 1 FROM proposals p WHERE p.work_id = t.work_id AND p.state <> 'withdrawn')
		GROUP BY t.work_id ORDER BY MIN(t.created_at), t.work_id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UnproposedLine{}
	for rows.Next() {
		var l UnproposedLine
		if err := rows.Scan(&l.WorkID, &l.Task, &l.Owner, &l.Title, &l.Project); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// PendingProposals is the ids of every proposal still waiting for an answer,
// oldest first, at most limit: what the sweep re-decides against its subject
// (work.WithdrawProposal).
func (s *ProposalStore) PendingProposals(ctx context.Context, limit int) ([]string, error) {
	return s.ids(ctx, `SELECT id FROM proposals WHERE state = 'pending' ORDER BY created_at, id LIMIT ?`, limit)
}

// TodosOfWork reads the to-dos on one line of work. It is what I2 (a to-do of
// it owed past a day) is read from outside a transaction: the rules' own pass
// decided the signals of a line without ever reading its to-dos, so I2 could
// not be one of them.
func (s *ProposalStore) TodosOfWork(ctx context.Context, workID string) ([]work.Todo, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, err
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT `+ledger.TodoColumns+` FROM todos WHERE work_id = ?`, workID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.Todo{}
	for rows.Next() {
		r, err := ledger.ScanTodo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r.Todo)
	}
	return out, rows.Err()
}

// DueProposals is the ids of pending proposals whose wait has passed.
func (s *ProposalStore) DueProposals(ctx context.Context, now time.Time) ([]string, error) {
	return s.ids(ctx, `SELECT id FROM proposals WHERE state = 'pending' AND expires_at <= ? ORDER BY expires_at, id`,
		now.Unix())
}
