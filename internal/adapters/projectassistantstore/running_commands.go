package projectassistantstore

import (
	"context"
	"database/sql"
	"errors"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// runningCommandsSchema keeps, per Bot, how many background commands its
// native session has running. Only a Bot with one running has a row. The
// host's tick writes it; the roster reads it beside background tasks.
const runningCommandsSchema = `CREATE TABLE IF NOT EXISTS project_assistant_running_commands (machine TEXT NOT NULL, bot TEXT NOT NULL, running INTEGER NOT NULL CHECK(running>0), PRIMARY KEY(machine,bot))`

var _ app.CommandRecords = (*Store)(nil)

// SetRunningCommands records the count and, when it changed, a roster
// change for the Bot, so a live roster and the phone's list move with it.
// An unchanged count is one read and writes nothing.
func (s *Store) SetRunningCommands(ctx context.Context, key pa.BotKey, running int64) error {
	if running < 0 || key.MachineID == "" || key.BotID == "" {
		return failure(pa.Invalid, "running_commands")
	}
	prior, err := runningCommandsOf(ctx, s.reader, key)
	if err != nil || prior == running {
		return err
	}
	unlock := s.lock(key)
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if prior, err = runningCommandsOf(ctx, tx, key); err != nil || prior == running {
		return err
	}
	if running == 0 {
		_, err = tx.ExecContext(ctx, `DELETE FROM project_assistant_running_commands WHERE machine=? AND bot=?`, key.MachineID, key.BotID)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO project_assistant_running_commands(machine,bot,running) VALUES(?,?,?)`, key.MachineID, key.BotID, running)
	}
	if err != nil {
		return err
	}
	if err = noteBackgroundOwner(ctx, tx, key); err != nil {
		return err
	}
	return s.commitRoster(ctx, tx, key.MachineID)
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func runningCommandsOf(ctx context.Context, q rowQuerier, key pa.BotKey) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT running FROM project_assistant_running_commands WHERE machine=? AND bot=?`, key.MachineID, key.BotID).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}

// runningCommandsOn is every Bot's count on one machine, or on all machines
// for an empty machine.
func runningCommandsOn(ctx context.Context, r interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, machine string) (map[pa.BotKey]int64, error) {
	rows, err := r.QueryContext(ctx, `SELECT machine,bot,running FROM project_assistant_running_commands WHERE ?='' OR machine=?`, machine, machine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[pa.BotKey]int64{}
	for rows.Next() {
		var key pa.BotKey
		var n int64
		if err = rows.Scan(&key.MachineID, &key.BotID, &n); err != nil {
			return nil, err
		}
		out[key] = n
	}
	return out, rows.Err()
}

// addRosterCommands shows running commands as the Bot's background work.
// They are not work handed elsewhere, so ActiveWork does not count them. A
// Bot whose turn ended while one still runs is working, not idle; a question
// or a failure it shows keeps its place.
func addRosterCommands(summary *pa.BotSummary, running int64) {
	if running <= 0 {
		return
	}
	if summary.BackgroundWork == nil {
		summary.BackgroundWork = &pa.BackgroundWork{}
	}
	summary.BackgroundWork.Commands = running
	if summary.Status == "idle" {
		summary.Status, summary.Activity = "working", ""
	}
}
