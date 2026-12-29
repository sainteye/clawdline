package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// retainedTraceSQL lists pa.RetainedTraceCategories as an SQL value list.
var retainedTraceSQL = "'" + strings.Join(pa.RetainedTraceCategories, "','") + "'"

// dropTurnProcess deletes what only a running turn needs, in the commit that
// stops it being the Bot's active turn: its process traces (streamed chunks,
// thoughts, tool steps) and the receipts of the events it published. Nothing
// can use either afterwards: incoming events for a turn that is not active
// are refused before their receipt is consulted, and the chat shows a past
// turn's messages, not its process. The machine's newest event is never
// deleted, so the event frontier a reader holds cannot move backwards.
func dropTurnProcess(ctx context.Context, tx *sql.Tx, key pa.BotKey, turn string) error {
	if turn == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM project_assistant_events WHERE machine=? AND bot=?
 AND `+safeJSONExtract("data", "$.kind")+`='trace_updated'
 AND json_extract(CAST(data AS TEXT),'$.trace.turn_id')=?
 AND coalesce(json_extract(CAST(data AS TEXT),'$.trace.category'),'') NOT IN (`+retainedTraceSQL+`)
 AND seq<(SELECT max(seq) FROM project_assistant_events WHERE machine=?)`,
		key.MachineID, key.BotID, turn, key.MachineID); err != nil {
		return err
	}
	prefix := pa.RuntimeEventCommandPrefix + turn + "-"
	_, err := tx.ExecContext(ctx, `DELETE FROM project_assistant_receipts WHERE machine=? AND bot=? AND operation=?
 AND substr(command_key,1,?)=?`, key.MachineID, key.BotID, string(pa.SendOperation), utf8.RuneCountInString(prefix), prefix)
	return err
}

// replaceRosterChange removes a Bot's earlier roster journal rows before its
// new one is appended. Every reader takes either the newest row per Bot or the
// rows after a frontier, and reads the Bot's current summary for each, so the
// newest row carries everything an older one could: a frontier before the
// removed rows still sees the Bot through its newest row.
func replaceRosterChange(ctx context.Context, tx *sql.Tx, key pa.BotKey) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM project_assistant_roster_changes WHERE machine=? AND bot=?`, key.MachineID, key.BotID)
	return err
}

// RetentionReport summarizes one bounded pass of Bot store retention cleanup.
type RetentionReport struct {
	Events            int64
	Receipts          int64
	BackgroundWorkers int64
	BackgroundTasks   int64
}

// RetentionCleaner prunes expired Bot event-journal rows, old command receipts
// and finished background worker aggregates without altering durable Bot facts
// in project_assistant_bot_facts. It holds raw SQLite handles directly so it
// stays independent of Store's write-lock surface.
type RetentionCleaner struct {
	db     *sql.DB
	reader *sql.DB
}

// NewRetentionCleaner constructs a cleaner backed by the writer db and an
// optional WAL reader pool (falling back to db when reader is nil).
func NewRetentionCleaner(db, reader *sql.DB) *RetentionCleaner {
	if reader == nil {
		reader = db
	}
	return &RetentionCleaner{db: db, reader: reader}
}

// RunPass executes one bounded pass across finished background workers,
// expired events and expired receipts. Workers run first so deleteBotFacts
// reclaims their rows in one transaction before scanning remaining tables.
func (c *RetentionCleaner) RunPass(ctx context.Context, now time.Time, retention time.Duration, batch int) (RetentionReport, error) {
	var rep RetentionReport
	if c == nil || c.db == nil || retention <= 0 || batch <= 0 {
		return rep, nil
	}
	workers, tasks, err := c.PruneFinishedBackgroundWorkers(ctx, now, retention, batch)
	rep.BackgroundWorkers = workers
	rep.BackgroundTasks = tasks
	if err != nil {
		return rep, err
	}
	events, err := c.PruneExpiredEvents(ctx, now, retention, batch)
	rep.Events = events
	if err != nil {
		return rep, err
	}
	receipts, err := c.PruneExpiredReceipts(ctx, now, retention, batch)
	rep.Receipts = receipts
	return rep, err
}

// PruneExpiredEvents deletes non-trace event-journal rows older than retention.
// Each machine's newest event seq is preserved so no reader frontier moves
// backwards; active turns and project_assistant_bot_facts are never touched.
func (c *RetentionCleaner) PruneExpiredEvents(ctx context.Context, now time.Time, retention time.Duration, batch int) (int64, error) {
	if c == nil || c.db == nil || retention <= 0 || batch <= 0 {
		return 0, nil
	}
	ok, err := tablesExist(ctx, c.reader, "project_assistant_events", "project_assistant_bots")
	if err != nil || !ok {
		return 0, err
	}
	cutoffUnix := now.UTC().Add(-retention).Unix()
	res, err := c.db.ExecContext(ctx, `DELETE FROM project_assistant_events WHERE seq IN (
		SELECT e.seq FROM project_assistant_events e
		LEFT JOIN project_assistant_bots b ON b.machine=e.machine AND b.bot=e.bot
		WHERE json_valid(CAST(e.data AS TEXT))
		  AND json_extract(CAST(e.data AS TEXT),'$.kind') <> 'trace_updated'
		  AND unixepoch(json_extract(CAST(e.data AS TEXT),'$.at')) < ?
		  AND e.seq < (SELECT max(seq) FROM project_assistant_events m WHERE m.machine=e.machine)
		  AND (
		    coalesce(`+safeJSONExtract("b.data", "$.Conversation.active_turn_id")+`,'') = ''
		    OR (
		      coalesce(json_extract(CAST(e.data AS TEXT),'$.turn.id'),'') <> `+safeJSONExtract("b.data", "$.Conversation.active_turn_id")+`
		      AND coalesce(json_extract(CAST(e.data AS TEXT),'$.message.turn_id'),'') <> `+safeJSONExtract("b.data", "$.Conversation.active_turn_id")+`
		      AND coalesce(json_extract(CAST(e.data AS TEXT),'$.permission.turn_id'),'') <> `+safeJSONExtract("b.data", "$.Conversation.active_turn_id")+`
		    )
		  )
		ORDER BY e.seq ASC
		LIMIT ?
	)`, cutoffUnix, batch)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PruneExpiredReceipts deletes command receipts whose recorded event_seq is
// strictly older than the retention window for their machine. Create receipts,
// EffectUnknown receipts, receipts without an event_seq and receipts pointing
// at open turns are always retained.
func (c *RetentionCleaner) PruneExpiredReceipts(ctx context.Context, now time.Time, retention time.Duration, batch int) (int64, error) {
	if c == nil || c.db == nil || retention <= 0 || batch <= 0 {
		return 0, nil
	}
	ok, err := tablesExist(ctx, c.reader, "project_assistant_receipts", "project_assistant_events", "project_assistant_bot_facts")
	if err != nil || !ok {
		return 0, err
	}
	cutoffUnix := now.UTC().Add(-retention).Unix()
	rows, err := c.reader.QueryContext(ctx, `SELECT m.machine,
		coalesce(
			(SELECT min(e.seq) FROM project_assistant_events e
			 WHERE e.machine=m.machine AND json_valid(CAST(e.data AS TEXT))
			   AND unixepoch(json_extract(CAST(e.data AS TEXT),'$.at')) >= ?),
			m.max_seq
		) AS cutoff_seq
		FROM (SELECT machine, max(seq) AS max_seq FROM project_assistant_events GROUP BY machine) m`, cutoffUnix)
	if err != nil {
		return 0, err
	}
	type machineCutoff struct {
		machine   string
		cutoffSeq int64
	}
	var cutoffs []machineCutoff
	for rows.Next() {
		var mc machineCutoff
		if err = rows.Scan(&mc.machine, &mc.cutoffSeq); err != nil {
			rows.Close()
			return 0, err
		}
		if mc.cutoffSeq > 0 {
			cutoffs = append(cutoffs, mc)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(cutoffs) == 0 {
		return 0, err
	}
	var deleted int64
	remaining := batch
	for _, mc := range cutoffs {
		if remaining <= 0 {
			break
		}
		res, err := c.db.ExecContext(ctx, `DELETE FROM project_assistant_receipts WHERE rowid IN (
			SELECT r.rowid FROM project_assistant_receipts r
			WHERE r.machine=?
			  AND r.operation <> 'create'
			  AND json_valid(CAST(r.data AS TEXT))
			  AND coalesce(json_extract(CAST(r.data AS TEXT),'$.state'),'') <> 'unknown'
			  AND CAST(coalesce(json_extract(CAST(r.data AS TEXT),'$.event_seq'), 0) AS INTEGER) > 0
			  AND CAST(json_extract(CAST(r.data AS TEXT),'$.event_seq') AS INTEGER) < ?
			  AND NOT EXISTS (
			    SELECT 1 FROM project_assistant_bot_facts f
			    WHERE f.machine=r.machine AND f.bot=r.bot AND f.collection='Turns'
			      AND json_valid(CAST(f.data AS TEXT))
			      AND json_extract(CAST(f.data AS TEXT),'$.state') IN ('queued','running','unknown')
			      AND f.member = coalesce(json_extract(CAST(r.data AS TEXT),'$.resource_id'),'')
			  )
			LIMIT ?
		)`, mc.machine, mc.cutoffSeq, remaining)
		if err != nil {
			return deleted, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return deleted, err
		}
		deleted += n
		remaining -= int(n)
	}
	return deleted, nil
}

// PruneFinishedBackgroundWorkers deletes background worker aggregates and
// terminal task rows older than retention. Workers with an active turn,
// pending permissions, open exchanges, unknown routine runs, or holding their
// machine's newest event seq are skipped. Tasks referenced by discovery_rounds
// keep their lightweight task row (with worker cleared) after worker deletion.
func (c *RetentionCleaner) PruneFinishedBackgroundWorkers(ctx context.Context, now time.Time, retention time.Duration, batch int) (int64, int64, error) {
	if c == nil || c.db == nil || retention <= 0 || batch <= 0 {
		return 0, 0, nil
	}
	ok, err := tablesExist(ctx, c.reader, "project_assistant_background_tasks", "project_assistant_bots", "project_assistant_bot_facts", "project_assistant_exchanges", "project_assistant_events")
	if err != nil || !ok {
		return 0, 0, err
	}
	hasDiscovery, err := tablesExist(ctx, c.reader, "discovery_rounds")
	if err != nil {
		return 0, 0, err
	}
	hasRoutineRuns, err := tablesExist(ctx, c.reader, "project_assistant_routine_runs")
	if err != nil {
		return 0, 0, err
	}
	cutoff := now.UTC().Add(-retention)
	query := `SELECT t.machine, t.bot, t.task, t.worker,
		coalesce(CAST(t.ended_at AS TEXT),''), coalesce(CAST(t.started_at AS TEXT),''), coalesce(CAST(t.data AS TEXT),'')
		FROM project_assistant_background_tasks t
		WHERE t.state IN ('succeeded','failed','cancelled','unknown')`
	if hasDiscovery {
		query += ` AND (t.worker<>'' OR NOT EXISTS (SELECT 1 FROM discovery_rounds d WHERE d.machine=t.machine AND d.bot=t.bot AND d.id=t.task))`
	}
	query += ` ORDER BY t.order_id ASC`
	rows, err := c.reader.QueryContext(ctx, query)
	if err != nil {
		return 0, 0, err
	}
	type candidate struct {
		machine, bot, task, worker string
	}
	var cands []candidate
	for rows.Next() {
		var cand candidate
		var endedAt, startedAt, raw string
		if err = rows.Scan(&cand.machine, &cand.bot, &cand.task, &cand.worker, &endedAt, &startedAt, &raw); err != nil {
			rows.Close()
			return 0, 0, err
		}
		at, ok := parseBackgroundTaskTime(endedAt, startedAt, raw)
		if !ok || !at.Before(cutoff) {
			continue
		}
		cands = append(cands, cand)
		if len(cands) >= batch {
			break
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(cands) == 0 {
		return 0, 0, err
	}
	var workersDeleted, tasksDeleted int64
	for _, cand := range cands {
		if err := ctx.Err(); err != nil {
			return workersDeleted, tasksDeleted, err
		}
		wDel, tDel, err := c.pruneOneBackgroundTask(ctx, cand.machine, cand.bot, cand.task, hasDiscovery, hasRoutineRuns)
		if err != nil {
			return workersDeleted, tasksDeleted, err
		}
		workersDeleted += wDel
		tasksDeleted += tDel
	}
	return workersDeleted, tasksDeleted, nil
}

func (c *RetentionCleaner) pruneOneBackgroundTask(ctx context.Context, machine, bot, task string, hasDiscovery, hasRoutineRuns bool) (int64, int64, error) {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	var state, worker, raw string
	err = tx.QueryRowContext(ctx, `SELECT state, worker, coalesce(CAST(data AS TEXT),'')
		FROM project_assistant_background_tasks
		WHERE machine=? AND bot=? AND task=?`, machine, bot, task).Scan(&state, &worker, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	switch state {
	case "succeeded", "failed", "cancelled", "unknown":
	default:
		return 0, 0, nil
	}
	if hasRoutineRuns {
		var unknownRun int
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_routine_runs
			WHERE machine=? AND bot=? AND state='unknown'
			  AND json_valid(?) AND id=coalesce(json_extract(?,'$.routine.routine_run_id'),'')`,
			machine, bot, raw, raw).Scan(&unknownRun); err != nil {
			return 0, 0, err
		}
		if unknownRun > 0 {
			return 0, 0, nil
		}
	}
	var workerDeleted int64
	if worker != "" {
		var workerRows int
		var activeTurn string
		var hasOwner int
		err = tx.QueryRowContext(ctx, `SELECT count(*),
			coalesce(max(`+safeJSONExtract("data", "$.Conversation.active_turn_id")+`),''),
			coalesce(max(CASE WHEN json_valid(CAST(data AS TEXT)) AND json_extract(CAST(data AS TEXT),'$.BackgroundOwner') IS NOT NULL THEN 1 ELSE 0 END),0)
			FROM project_assistant_bots WHERE machine=? AND bot=?`, machine, worker).Scan(&workerRows, &activeTurn, &hasOwner)
		if err != nil {
			return 0, 0, err
		}
		if workerRows > 0 {
			if hasOwner == 0 || activeTurn != "" {
				return 0, 0, nil
			}
			var pendingPerms int
			if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_bot_facts
				WHERE machine=? AND bot=? AND collection='Permissions'
				  AND json_valid(CAST(data AS TEXT))
				  AND json_extract(CAST(data AS TEXT),'$.state')='pending'`, machine, worker).Scan(&pendingPerms); err != nil {
				return 0, 0, err
			}
			if pendingPerms > 0 {
				return 0, 0, nil
			}
			var openExchanges int
			if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_exchanges
				WHERE machine=? AND (source=? OR target=?)
				  AND (outstanding=1 OR (json_valid(CAST(data AS TEXT)) AND json_extract(CAST(data AS TEXT),'$.delivery') IN ('waiting','queued')))`,
				machine, worker, worker).Scan(&openExchanges); err != nil {
				return 0, 0, err
			}
			if openExchanges > 0 {
				return 0, 0, nil
			}
			var holdsFrontier int
			if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_events e
				WHERE e.machine=? AND e.bot=?
				  AND e.seq=(SELECT max(seq) FROM project_assistant_events m WHERE m.machine=e.machine)`,
				machine, worker).Scan(&holdsFrontier); err != nil {
				return 0, 0, err
			}
			if holdsFrontier > 0 {
				return 0, 0, nil
			}
			if err = deleteBotFacts(ctx, tx, pa.BotKey{MachineID: machine, BotID: worker}); err != nil && pa.Code(err) != pa.NotFound {
				return 0, 0, err
			}
			workerDeleted = 1
		}
	}
	var discoveryRef int
	if hasDiscovery {
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM discovery_rounds WHERE machine=? AND bot=? AND id=?`,
			machine, bot, task).Scan(&discoveryRef); err != nil {
			return 0, 0, err
		}
	}
	var taskDeleted int64
	if discoveryRef > 0 {
		if worker != "" {
			if _, err = tx.ExecContext(ctx, `UPDATE project_assistant_background_tasks SET worker='' WHERE machine=? AND bot=? AND task=?`,
				machine, bot, task); err != nil {
				return 0, 0, err
			}
		} else {
			return 0, 0, nil
		}
	} else {
		res, err := tx.ExecContext(ctx, `DELETE FROM project_assistant_background_tasks WHERE machine=? AND bot=? AND task=?`,
			machine, bot, task)
		if err != nil {
			return 0, 0, err
		}
		taskDeleted, err = res.RowsAffected()
		if err != nil {
			return 0, 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, 0, err
	}
	return workerDeleted, taskDeleted, nil
}

func tablesExist(ctx context.Context, r *sql.DB, names ...string) (bool, error) {
	if len(names) == 0 {
		return true, nil
	}
	placeholders := strings.Repeat("?,", len(names))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, len(names))
	for i, name := range names {
		args[i] = name
	}
	var count int
	err := r.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN (`+placeholders+`)`, args...).Scan(&count)
	return count == len(names), err
}

func parseBackgroundTaskTime(endedAt, startedAt, dataJSON string) (time.Time, bool) {
	if t, ok := parseStoredTimestamp(endedAt); ok {
		return t, true
	}
	if t, ok := parseStoredTimestamp(startedAt); ok {
		return t, true
	}
	if dataJSON != "" {
		var meta struct {
			CreatedAt string `json:"created_at"`
		}
		if json.Unmarshal([]byte(dataJSON), &meta) == nil {
			if t, ok := parseStoredTimestamp(meta.CreatedAt); ok {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

func parseStoredTimestamp(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if idx := strings.Index(s, " m="); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999 -0700 MST",
		"2006-01-02 15:04:05 -0700 MST",
		"2006-01-02 15:04:05.999999999 -0700",
		"2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}
