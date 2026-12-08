package taskstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	domainledger "github.com/sainteye/clawdline/internal/domain/ledger"
)

// The outbox: side effects recorded as intent in the transaction that owes
// them, and run after it commits (D08, G14).
//
// A tab to close, a message to type, a checkout to make — none of those may
// happen inside a transaction, because a transaction is the write right and
// the world does not roll back. And none of them may happen before the fact
// that owes them is durable, because a crash in between leaves an effect
// nobody recorded (the first broker made a task's worktree before the task
// existed). So the fact and a row here are one commit, and the effect runs
// afterwards, by whoever owns the row.
//
// An effect's life is `pending` → `started` → `done` | `failed` | `unknown`.
// `started` is committed before the effect is attempted, and it is what makes
// "exactly once" something this table can answer rather than hope:
//
//   - a row still `pending` after its owner died was never attempted, and the
//     next owner runs it — once;
//   - a row `started` after its owner died may or may not have happened. An
//     effect that can tell (a checkout that exists, a session already gone) is
//     run again and finds out; one that cannot — bytes typed into somebody's
//     terminal — is recorded `unknown` and not repeated, because typing it
//     twice is the failure and unknown is not permission (DG-7).
//
// Ownership is a handle's name: its pid and a nonce minted at Open. Another
// owner's row is taken over only when that owner is provably gone — the system
// answers that there is no such process, or it is this very pid under an
// earlier nonce, which is a process that has since been replaced by this one.

const outboxSchema = `
CREATE TABLE IF NOT EXISTS outbox (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  kind          TEXT    NOT NULL,
  subject       TEXT    NOT NULL,
  payload       TEXT    NOT NULL DEFAULT '',
  state         TEXT    NOT NULL,
  owner         TEXT    NOT NULL,
  attempts      INTEGER NOT NULL DEFAULT 0,
  created_at    INTEGER NOT NULL,
  started_at    INTEGER NOT NULL DEFAULT 0,
  finished_at   INTEGER NOT NULL DEFAULT 0,
  outcome       TEXT    NOT NULL DEFAULT '',
  receipt_scope TEXT    NOT NULL DEFAULT '',
  receipt_actor TEXT    NOT NULL DEFAULT '',
  receipt_key   TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS outbox_open ON outbox(state, id);
`

// Owner is this handle's name, as it is written on what it owns.
func (s *OutboxStore) Owner() string { return s.base.Owner().String() }

// AppendEffectTx shares an existing transaction on this Store's primary database.
// The composition owner supplies that transaction; no network or nested write lock is used.
func (s *OutboxStore) AppendEffectTx(ctx context.Context, tx *sql.Tx, effect Effect) error {
	_, err := ledger.InsertEffect(ctx, tx, s.Owner(), effect)
	return err
}

var ErrEffectTaken = domainledger.ErrEffectTaken

// StartEffect marks one of this handle's effects `started`, committed, before
// the caller attempts it. It answers the effect as it was just before —
// Attempts tells a caller that took the row over whether an earlier owner had
// already begun it.
func (s *OutboxStore) StartEffect(ctx context.Context, id int64) (Effect, error) {
	var before Effect
	err := s.base.Write(ctx, func(tx *sql.Tx) (int64, error) {
		e, err := ledger.ScanEffect(tx.QueryRowContext(ctx, `SELECT `+ledger.EffectColumns+` FROM outbox WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrEffectTaken
		}
		if err != nil {
			return 0, err
		}
		if e.Owner != s.Owner() || (e.State != EffectPending && e.State != EffectStarted) {
			return 0, ErrEffectTaken
		}
		before = e
		_, err = tx.ExecContext(ctx,
			`UPDATE outbox SET state = 'started', attempts = attempts + 1, started_at = ? WHERE id = ?`,
			time.Now().Unix(), id)
		return 1, err
	})
	return before, err
}

// StartPendingEffect marks one of this handle's pending effects `started`,
// committed, before a non-idempotent caller attempts it. Unlike StartEffect,
// it never transitions an already-started row or bumps its attempts counter:
// when the authoritative row is already `started` under this owner, it returns
// (before, false, nil) so the caller settles it as unknown without running it
// a second time.
func (s *OutboxStore) StartPendingEffect(ctx context.Context, id int64) (Effect, bool, error) {
	var before Effect
	var startedNow bool
	err := s.base.Write(ctx, func(tx *sql.Tx) (int64, error) {
		e, err := ledger.ScanEffect(tx.QueryRowContext(ctx, `SELECT `+ledger.EffectColumns+` FROM outbox WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrEffectTaken
		}
		if err != nil {
			return 0, err
		}
		if e.Owner != s.Owner() || (e.State != EffectPending && e.State != EffectStarted) {
			return 0, ErrEffectTaken
		}
		before = e
		if e.State != EffectPending {
			return 0, nil
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE outbox SET state = 'started', attempts = attempts + 1, started_at = ? WHERE id = ? AND state = 'pending'`,
			time.Now().Unix(), id)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		startedNow = n == 1
		return n, nil
	})
	return before, startedNow, err
}

// FinishEffect records how one of this handle's started effects ended, with
// the events that say so and — when the effect answers a request — the
// request's receipt, all in one transaction.
func (s *OutboxStore) FinishEffect(ctx context.Context, id int64, state, outcome string, events []Event, answer *ReceiptAnswer) error {
	return s.base.Write(ctx, func(tx *sql.Tx) (int64, error) {
		return finishEffect(ctx, tx, s.Owner(), id, state, outcome, events, answer)
	})
}

// FinishEffect records an effect alongside the broker row it changed.
func (t *Tx) FinishEffect(id int64, state, outcome string, events []Event, answer *ReceiptAnswer) error {
	n, err := finishEffect(t.ctx, t.tx, t.owner, id, state, outcome, events, answer)
	t.wrote += n
	return err
}

func finishEffect(ctx context.Context, tx *sql.Tx, owner string, id int64, state, outcome string, events []Event, answer *ReceiptAnswer) (int64, error) {
	switch state {
	case EffectDone, EffectFailed, EffectUnknown:
	default:
		return 0, fmt.Errorf("effect cannot finish as %q", state)
	}
	e, err := ledger.ScanEffect(tx.QueryRowContext(ctx, `SELECT `+ledger.EffectColumns+` FROM outbox WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrEffectTaken
	}
	if err != nil {
		return 0, err
	}
	if e.Owner != owner || (e.State != EffectStarted && !(state == EffectUnknown && e.State == EffectPending)) {
		return 0, ErrEffectTaken
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE outbox SET state = ?, outcome = ?, finished_at = ? WHERE id = ?`,
		state, outcome, time.Now().Unix(), id); err != nil {
		return 0, err
	}
	changed := int64(1)
	if e.Receipt != nil && answer != nil {
		if err := ledger.CompleteReceipt(ctx, tx, owner, *e.Receipt, *answer); err != nil {
			return 0, err
		}
		changed++
	}
	if err := ledger.InsertEvents(ctx, tx, events); err != nil {
		return 0, err
	}
	return changed + int64(len(events)), nil
}

// AdoptEffects takes over every unfinished effect whose owner is provably
// gone, and answers them — this handle's now — oldest first. Its own
// unfinished effects are not included: they belong to a caller in this
// process that is running them.
func (s *OutboxStore) AdoptEffects(ctx context.Context) ([]Effect, error) {
	var out []Effect
	err := s.base.Write(ctx, func(tx *sql.Tx) (int64, error) {
		rows, err := tx.QueryContext(ctx,
			`SELECT `+ledger.EffectColumns+` FROM outbox WHERE state IN ('pending', 'started') ORDER BY id ASC`)
		if err != nil {
			return 0, err
		}
		var open []Effect
		for rows.Next() {
			e, err := ledger.ScanEffect(rows)
			if err != nil {
				rows.Close()
				return 0, err
			}
			open = append(open, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		changed := int64(0)
		for _, e := range open {
			if !s.OwnerGone(e.Owner) {
				continue
			}
			res, err := tx.ExecContext(ctx,
				`UPDATE outbox SET owner = ? WHERE id = ? AND owner = ?`, s.Owner(), e.ID, e.Owner)
			if err != nil {
				return 0, err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				// The request the effect answers moves with it: finishing the
				// effect completes that receipt, and only its holder may.
				if e.Receipt != nil {
					if _, err := tx.ExecContext(ctx,
						`UPDATE request_receipts SET owner = ? WHERE scope = ? AND actor = ? AND key = ? AND state = 'pending'`,
						s.Owner(), e.Receipt.Scope, e.Receipt.Actor, e.Receipt.Key); err != nil {
						return 0, err
					}
				}
				e.Owner = s.Owner()
				out = append(out, e)
				changed++
			}
		}
		return changed, nil
	})
	return out, err
}

// OwnOpenEffects answers this handle's own unfinished effects, oldest first.
//
// AdoptEffects deliberately leaves these alone: a row this process owns is
// normally a row this process is running. "Normally" is the word that cost
// something. An effect is recorded inside the request that owes it and run
// straight afterwards, and a request whose caller has gone can fail between
// the two — the store write that would mark the row `started` takes the
// request's context, and a cancelled context fails it. The row then stays
// `pending` under a live owner: AdoptEffects will not take it, because its
// owner is not gone, and nothing else in the process is running it. The
// receipt it answers stays `pending` with it, and every resend of that
// Idempotency-Key is told `request_in_progress` — for the life of the daemon.
//
// So the caller reads its own open rows too, and settles the ones nothing in
// this process is holding. Which rows those are is a question only the process
// can answer, so it answers it (orchestrator/effects.go): this is the read.
func (s *OutboxStore) OwnOpenEffects(ctx context.Context) ([]Effect, error) {
	if err := reading(); err != nil {
		return nil, err
	}
	rows, err := s.base.Reader().QueryContext(ctx,
		`SELECT `+ledger.EffectColumns+` FROM outbox WHERE state IN ('pending', 'started') AND owner = ? ORDER BY id ASC`,
		s.Owner())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Effect{}
	for rows.Next() {
		e, err := ledger.ScanEffect(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// OutboxCounts is the outbox's shape at one moment, for /v1/diagnostics.
type OutboxCounts struct {
	Pending, Started, Done, Failed, Unknown int
	OldestOpen                              time.Time
}

// OutboxCounts reads the outbox's totals.
func (s *OutboxStore) OutboxCounts(ctx context.Context) (OutboxCounts, error) {
	var out OutboxCounts
	if err := reading(); err != nil {
		return out, err
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT state, COUNT(*) FROM outbox GROUP BY state`)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var state string
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			rows.Close()
			return out, err
		}
		switch state {
		case EffectPending:
			out.Pending = n
		case EffectStarted:
			out.Started = n
		case EffectDone:
			out.Done = n
		case EffectFailed:
			out.Failed = n
		case EffectUnknown:
			out.Unknown = n
		}
	}
	if err := rows.Err(); err != nil {
		return OutboxCounts{}, err
	}
	var oldest sql.NullInt64
	if err := s.base.Reader().QueryRowContext(ctx,
		`SELECT MIN(created_at) FROM outbox WHERE state IN ('pending', 'started')`).Scan(&oldest); err != nil {
		return out, err
	}
	if oldest.Valid {
		out.OldestOpen = ledger.TimeOrZero(oldest.Int64)
	}
	return out, nil
}

// Effects reads every effect of one kind about one subject, oldest first —
// for the tests and the diagnostics that ask what became of one intent.
func (s *OutboxStore) Effects(ctx context.Context, kind, subject string) ([]Effect, error) {
	if err := reading(); err != nil {
		return nil, err
	}
	rows, err := s.base.Reader().QueryContext(ctx,
		`SELECT `+ledger.EffectColumns+` FROM outbox WHERE kind = ? AND subject = ? ORDER BY id ASC`, kind, subject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Effect{}
	for rows.Next() {
		e, err := ledger.ScanEffect(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// OwnerGone reports whether the store handle named — a task's dispatcher, an
// effect's owner — is provably not running any more.
func (s *OutboxStore) OwnerGone(name string) bool { return s.base.Owner().Gone(name) }

// RecordIntent records events and the effects they owe, in one transaction,
// for an intent that belongs to no task row — a message one session sends
// another. The effects come back with their ids, this handle's to run.
func (s *OutboxStore) RecordIntent(ctx context.Context, events []Event, effects []Effect) ([]int64, error) {
	var ids []int64
	err := s.base.Write(ctx, func(tx *sql.Tx) (int64, error) {
		if err := ledger.InsertEvents(ctx, tx, events); err != nil {
			return 0, err
		}
		for _, e := range effects {
			id, err := ledger.InsertEffect(ctx, tx, s.Owner(), e)
			if err != nil {
				return 0, err
			}
			ids = append(ids, id)
		}
		return int64(len(events) + len(effects)), nil
	})
	return ids, err
}
