package store

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
)

// WriteStats is the store's account of its own writes since it opened.
type WriteStats = sqlitedb.WriteStats

// Stats reads the write account.
func (s *Store) Stats() WriteStats { return s.base.Stats() }

// ObserveFailing hands f each change of the store's failing state. f runs on
// the writer's goroutine and must not block.
func (s *Store) ObserveFailing(f func(failing bool)) { s.base.ObserveFailing(f) }

// Health is whether the store answers at all, and how much it holds.
type Health struct {
	Ready bool
	Err   string
	Tasks int
	// Changes is SQLite's own count of rows this process's connection has
	// changed since it opened, across every table and every writer — not just
	// the broker's. It is the number that would move if anything wrote.
	Changes int64
}

// Health asks the store two cheap questions. A store that cannot answer them
// is `ready: false` with its own sentence, never an empty one: an unreadable
// store and a store with no tasks are different facts.
func (s *Store) Health(ctx context.Context) Health {
	var h Health
	if err := s.base.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM broker_tasks`).Scan(&h.Tasks); err != nil {
		h.Err = err.Error()
		return h
	}
	base := s.base.SnapshotHealth(ctx)
	h.Ready, h.Err, h.Changes = base.Ready, base.Err, base.Changes
	return h
}

// EventCount is how many events of one kind the log holds, or of every kind
// when kind is empty. For the checks that a fact was recorded exactly once,
// and that an observation was not recorded at all.
func (s *Store) EventCount(ctx context.Context, kind string) (int, error) {
	var n int
	var err error
	if kind == "" {
		err = s.base.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM events`).Scan(&n)
	} else {
		err = s.base.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE kind = ?`, kind).Scan(&n)
	}
	return n, err
}
