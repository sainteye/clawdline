package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// A Bot's dream bookmark, and the runs its Dreams view shows and can undo.
// Older daemons ignore both tables; the memory entries a run writes are
// ordinary entries whose last source has kind "dream".
// DreamStore manages Bot dream bookmarks and runs while sharing the Store Bot
// lock and memory write transaction helpers.
type DreamStore struct {
	core *Store
}

func NewDreamStore(core *Store) *DreamStore { return &DreamStore{core: core} }

var _ app.DreamRepository = (*DreamStore)(nil)

const dreamStateSchema = `CREATE TABLE IF NOT EXISTS project_assistant_bot_dream_state (
 machine TEXT NOT NULL, bot TEXT NOT NULL, data BLOB NOT NULL, PRIMARY KEY(machine,bot))`

const dreamRunsSchema = `CREATE TABLE IF NOT EXISTS project_assistant_bot_dreams (
 machine TEXT NOT NULL, bot TEXT NOT NULL, id TEXT NOT NULL, at TEXT NOT NULL, data BLOB NOT NULL, PRIMARY KEY(machine,bot,id))`

// DreamState is the Bot's bookmark; a Bot that never dreamed reads zero.
func (s *DreamStore) DreamState(ctx context.Context, key pa.BotKey) (pa.DreamState, error) {
	var raw []byte
	err := s.core.db.QueryRowContext(ctx, `SELECT data FROM project_assistant_bot_dream_state WHERE machine=? AND bot=?`, key.MachineID, key.BotID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return pa.DreamState{}, nil
	}
	if err != nil {
		return pa.DreamState{}, err
	}
	var state pa.DreamState
	return state, json.Unmarshal(raw, &state)
}

// SaveDreamState moves the bookmark for a run that changed nothing, holding
// the Bot lock and verifying the Bot still exists so a late no-op dream racing
// DeleteBot cannot re-insert an orphaned dream-state row.
func (s *DreamStore) SaveDreamState(ctx context.Context, key pa.BotKey, state pa.DreamState) error {
	unlock := s.core.lock(key)
	defer unlock()
	tx, err := s.core.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM project_assistant_bots WHERE machine=? AND bot=?`, key.MachineID, key.BotID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return failure(pa.NotFound, "bot")
	} else if err != nil {
		return err
	}
	if err := writeDreamState(ctx, tx, key, state); err != nil {
		return err
	}
	return tx.Commit()
}

func writeDreamState(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, key pa.BotKey, state pa.DreamState) error {
	raw, err := json.Marshal(state)
	if err == nil {
		_, err = db.ExecContext(ctx, `INSERT INTO project_assistant_bot_dream_state(machine,bot,data) VALUES(?,?,?) ON CONFLICT(machine,bot) DO UPDATE SET data=excluded.data`, key.MachineID, key.BotID, raw)
	}
	return err
}

// DreamRuns is the Bot's kept runs, newest first.
func (s *DreamStore) DreamRuns(ctx context.Context, key pa.BotKey) ([]pa.DreamRun, error) {
	rows, err := s.core.db.QueryContext(ctx, `SELECT data FROM project_assistant_bot_dreams WHERE machine=? AND bot=? ORDER BY at DESC, id DESC LIMIT ?`, key.MachineID, key.BotID, pa.MaxDreamRuns)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []pa.DreamRun{}
	for rows.Next() {
		var raw []byte
		var run pa.DreamRun
		if err = rows.Scan(&raw); err == nil {
			err = json.Unmarshal(raw, &run)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

// DreamRun reads one kept run.
func (s *DreamStore) DreamRun(ctx context.Context, key pa.BotKey, id string) (pa.DreamRun, error) {
	var raw []byte
	err := s.core.db.QueryRowContext(ctx, `SELECT data FROM project_assistant_bot_dreams WHERE machine=? AND bot=? AND id=?`, key.MachineID, key.BotID, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return pa.DreamRun{}, failure(pa.NotFound, "dream")
	}
	var run pa.DreamRun
	if err == nil {
		err = json.Unmarshal(raw, &run)
	}
	return run, err
}

// ApplyDream writes a run's memory changes, its record and the bookmark in
// one transaction, compare-and-swap on the memory revision the run read: a
// person's or the Bot's write in between makes the whole run wait for the
// next day rather than land on memory it did not see. Removes take entries
// out without forgetting them (their text moved into a note, or undo takes
// back what the run added): no tombstone, no fresh session, no cleared
// routine progress. Undo names the run it reverses instead of a new one.
func (s *DreamStore) ApplyDream(ctx context.Context, in app.DreamWrite) (pa.MemoryRevision, error) {
	if in.Command.Operation != pa.MemorySaveOperation {
		return pa.MemoryRevision{}, failure(pa.ScopeDenied, "memory_command")
	}
	unlock := s.core.lock(in.Command.Key)
	defer unlock()
	return s.core.changeMemory(ctx, in.Command, func(a *aggregate) error {
		if in.Project != a.Bot.Project {
			return failure(pa.ScopeDenied, "dream_project")
		}
		if in.ExpectedRevision != a.Memory.Revision {
			return failure(pa.StaleVersion, "memory")
		}
		live := 0
		for _, e := range a.Entries {
			if !e.Forgotten {
				live++
			}
		}
		for _, id := range in.Removes {
			if e, ok := a.Entries[id]; !ok || e.Forgotten {
				return failure(pa.ContextStale, "dream_remove")
			}
		}
		for _, entry := range in.Upserts {
			if entry.Key != in.Command.Key {
				return failure(pa.ScopeDenied, "memory_entry")
			}
			entry.Revision = a.Memory.Revision
			if err := pa.ValidateMemoryWrite(entry, a.Memory, in.ExpectedRevision); err != nil {
				return err
			}
			if old, ok := a.Entries[entry.ID]; ok && old.Forgotten {
				return failure(pa.ContextStale, "forgotten_entry")
			} else if !ok {
				live++
			}
		}
		if live-len(in.Removes) > pa.MaxMemoryEntries {
			return failure(pa.CapacityFull, "memory_entries")
		}
		a.Memory.Revision++
		now := time.Now().UTC()
		for _, id := range in.Removes {
			delete(a.Entries, id)
		}
		for _, entry := range in.Upserts {
			entry.UpdatedAt, entry.Revision, entry.Forgotten = now, a.Memory.Revision, false
			a.Entries[entry.ID] = entry
		}
		return nil
	}, func(tx *sql.Tx, a aggregate) error {
		key := in.Command.Key
		if in.Undo != "" {
			run, err := dreamRunTx(ctx, tx, key, in.Undo)
			if err != nil {
				return err
			}
			if run.Undone {
				return failure(pa.StaleVersion, "dream_undone")
			}
			run.Undone = true
			raw, _ := json.Marshal(run)
			_, err = tx.ExecContext(ctx, `UPDATE project_assistant_bot_dreams SET data=? WHERE machine=? AND bot=? AND id=?`, raw, key.MachineID, key.BotID, in.Undo)
			return err
		}
		if in.Run == nil {
			return failure(pa.Invalid, "dream_run")
		}
		raw, err := json.Marshal(in.Run)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO project_assistant_bot_dreams(machine,bot,id,at,data) VALUES(?,?,?,?,?)`, key.MachineID, key.BotID, in.Run.ID, in.Run.At.UTC().Format(time.RFC3339Nano), raw); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM project_assistant_bot_dreams WHERE machine=? AND bot=? AND id NOT IN (SELECT id FROM project_assistant_bot_dreams WHERE machine=? AND bot=? ORDER BY at DESC, id DESC LIMIT ?)`,
			key.MachineID, key.BotID, key.MachineID, key.BotID, pa.MaxDreamRuns); err != nil {
			return err
		}
		return writeDreamState(ctx, tx, key, in.State)
	})
}

func dreamRunTx(ctx context.Context, tx *sql.Tx, key pa.BotKey, id string) (pa.DreamRun, error) {
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT data FROM project_assistant_bot_dreams WHERE machine=? AND bot=? AND id=?`, key.MachineID, key.BotID, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return pa.DreamRun{}, failure(pa.NotFound, "dream")
	}
	var run pa.DreamRun
	if err == nil {
		err = json.Unmarshal(raw, &run)
	}
	return run, err
}

// purgeForgottenDreams deletes every kept run that created, changed or holds
// the former text of an entry now forgotten: the Dreams view and its undo
// must not keep what the person had forgotten.
func purgeForgottenDreams(ctx context.Context, key pa.BotKey) func(*sql.Tx, aggregate) error {
	return func(tx *sql.Tx, a aggregate) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, data FROM project_assistant_bot_dreams WHERE machine=? AND bot=?`, key.MachineID, key.BotID)
		if err != nil {
			return err
		}
		var purge []string
		for rows.Next() {
			var id string
			var raw []byte
			var run pa.DreamRun
			if err = rows.Scan(&id, &raw); err == nil {
				err = json.Unmarshal(raw, &run)
			}
			if err != nil {
				rows.Close()
				return err
			}
			ids := append([]string{}, run.Created...)
			for _, e := range run.Before {
				ids = append(ids, e.ID)
			}
			for _, entry := range ids {
				if e, ok := a.Entries[entry]; ok && e.Forgotten {
					purge = append(purge, id)
					break
				}
			}
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
		for _, id := range purge {
			if _, err = tx.ExecContext(ctx, `DELETE FROM project_assistant_bot_dreams WHERE machine=? AND bot=? AND id=?`, key.MachineID, key.BotID, id); err != nil {
				return err
			}
		}
		return nil
	}
}

// DreamMemory is what a run reads of the Bot's memory in one snapshot: the
// revision, every live entry whole (note bodies included), and the text of
// entries the person had forgotten, which a run must not write back.
func (s *DreamStore) DreamMemory(ctx context.Context, key pa.BotKey) (pa.MemoryRevision, []pa.MemoryEntry, []string, error) {
	a, err := load(ctx, s.core.db, key)
	if err != nil {
		return pa.MemoryRevision{}, nil, nil, err
	}
	var live []pa.MemoryEntry
	var forgotten []string
	for _, e := range a.Entries {
		if e.Forgotten {
			if e.Text != "" {
				forgotten = append(forgotten, e.Text)
			}
			continue
		}
		live = append(live, e)
	}
	sort.Slice(live, func(i, j int) bool {
		if live[i].Revision != live[j].Revision {
			return live[i].Revision < live[j].Revision
		}
		return live[i].ID < live[j].ID
	})
	return a.Memory, live, forgotten, nil
}
