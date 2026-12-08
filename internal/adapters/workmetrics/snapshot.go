// Package workmetrics reads local, retained facts without changing their stores.
package workmetrics

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/workmetrics"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type record[T any] struct {
	key pa.BotKey
	val T
}

type snapshot struct {
	turns         []record[pa.Turn]
	messages      []record[pa.Message]
	permissions   []record[pa.PermissionOffer]
	work          []record[pa.WorkLink]
	offeredAt     map[ref]time.Time
	exchanges     []record[pa.Exchange]
	tasks         []record[brokerstate.Record]
	roots         []record[model.RootAssignment]
	reports       []delivery
	background    []backgroundWorker
	hiddenWorkers map[pa.BotKey]bool
	landings      []boardLanding
	decisions     []decision
	notes         []note
}

type delivery struct {
	workmetrics.Commit
	id, assignment, conversation, terminal string
	at                                     time.Time
}

type boardLanding struct {
	session, repository, commit string
	at                          int64
}

type decision struct {
	id, session, task string
	at                int64
}

type note struct {
	id, source string
	at         int64
}

type backgroundWorker struct {
	owner  pa.BotKey
	worker string
	task   string
	origin string
}

func NewReader(db *sql.DB) workmetrics.Reader {
	return func(ctx context.Context, window workmetrics.Window, now time.Time, update contract.UpdateStatus) (workmetrics.Report, error) {
		return readReport(ctx, db, window, now, resolver(ctx, update))
	}
}

func readReport(ctx context.Context, db *sql.DB, window workmetrics.Window, now time.Time, resolve workmetrics.Resolve) (workmetrics.Report, error) {
	s, err := readSnapshot(ctx, db, window.Since)
	if err != nil {
		return workmetrics.Report{}, err
	}
	g := s.graph()
	return g.Report(ctx, window, now, resolve)
}

func readSnapshot(ctx context.Context, db *sql.DB, since time.Time) (snapshot, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return snapshot{}, err
	}
	defer tx.Rollback()
	s := snapshot{offeredAt: map[ref]time.Time{}, hiddenWorkers: map[pa.BotKey]bool{}}
	for _, read := range []func() error{
		func() error { return s.readBotFacts(ctx, tx, since) },
		func() error { return s.readBroker(ctx, tx, since) },
		func() error { return s.readAttention(ctx, tx, since) },
	} {
		if err := read(); err != nil {
			return snapshot{}, err
		}
	}
	return s, tx.Commit()
}

func (s *snapshot) readBotFacts(ctx context.Context, tx *sql.Tx, since time.Time) error {
	events, err := readJSON[pa.Event](ctx, tx, `WITH candidates AS (
		SELECT seq,machine,bot,CAST(data AS TEXT) AS data,json_extract(CAST(data AS TEXT),'$.kind') AS kind
		FROM project_assistant_events
	)
	SELECT e.machine,e.bot,json_remove(e.data,'$.turn.instructions','$.turn.attempts','$.message.text','$.message.attachments','$.message.files','$.message.exchange','$.permission.options','$.work.report_files')
	FROM candidates e
	WHERE unixepoch(json_extract(e.data,'$.at'))>=? AND e.kind IN ('message_created','turn_updated','permission_offered','permission_answered','work_updated')
	AND (e.kind='permission_offered' OR NOT EXISTS (
		SELECT 1 FROM project_assistant_bot_facts f WHERE f.machine=e.machine AND f.bot=e.bot
		AND f.collection=CASE e.kind WHEN 'message_created' THEN 'Messages' WHEN 'turn_updated' THEN 'Turns'
		WHEN 'work_updated' THEN 'WorkLinks' ELSE 'Permissions' END
		AND f.member=COALESCE(json_extract(e.data,'$.message.id'),json_extract(e.data,'$.turn.id'),
			json_extract(e.data,'$.permission.id'),json_extract(e.data,'$.work.id'))
	))
	ORDER BY e.seq`, since.Unix())
	if err != nil {
		return err
	}
	for _, row := range events {
		e := row.val
		if e.Turn != nil {
			s.turns = append(s.turns, record[pa.Turn]{row.key, *e.Turn})
		}
		if e.Message != nil {
			s.messages = append(s.messages, record[pa.Message]{row.key, *e.Message})
		}
		if e.Permission != nil {
			s.permissions = append(s.permissions, record[pa.PermissionOffer]{row.key, *e.Permission})
			id := scoped("offer", row.key, e.Permission.ID)
			if e.Kind == pa.PermissionOffered && s.offeredAt[id].IsZero() {
				s.offeredAt[id] = e.At
			}
		}
		if e.Work != nil {
			s.work = append(s.work, record[pa.WorkLink]{row.key, *e.Work})
		}
	}
	for _, load := range []func() error{
		func() error { return addFacts(ctx, tx, "Turns", since, &s.turns) },
		func() error { return addFacts(ctx, tx, "Messages", since, &s.messages) },
		func() error { return addFacts(ctx, tx, "WorkLinks", since, &s.work) },
		func() error { return addFacts(ctx, tx, "Permissions", since, &s.permissions) },
	} {
		if err := load(); err != nil {
			return err
		}
	}
	s.exchanges, err = readJSON[pa.Exchange](ctx, tx, `SELECT machine,source,
		json_remove(CAST(data AS TEXT),'$.request','$.reply','$.notes') FROM project_assistant_exchanges
		WHERE COALESCE(unixepoch(json_extract(CAST(data AS TEXT),'$.request_at')),?)>=?
		   OR unixepoch(json_extract(CAST(data AS TEXT),'$.reply_at'))>=?
		   OR outstanding<>0`, since.Unix(), since.Unix(), since.Unix())
	if err != nil {
		return err
	}
	return s.readBackground(ctx, tx, since)
}

func (s *snapshot) readBackground(ctx context.Context, tx *sql.Tx, since time.Time) error {
	if err := readRows(ctx, tx, `SELECT machine,bot FROM project_assistant_bots
		WHERE json_type(CAST(data AS TEXT),'$.BackgroundOwner')='object'`, nil, func(r *sql.Rows) error {
		var key pa.BotKey
		if err := r.Scan(&key.MachineID, &key.BotID); err != nil {
			return err
		}
		s.hiddenWorkers[key] = true
		return nil
	}); err != nil {
		return err
	}
	return readRows(ctx, tx, `SELECT machine,bot,task,worker,COALESCE(json_extract(CAST(data AS TEXT),'$.origin_turn_id'),'')
		FROM project_assistant_background_tasks WHERE worker<>''
			AND (ended_at IS NULL OR unixepoch(ended_at)>=?)`, []any{since.Unix()}, func(r *sql.Rows) error {
		var w backgroundWorker
		if err := r.Scan(&w.owner.MachineID, &w.owner.BotID, &w.task, &w.worker, &w.origin); err != nil {
			return err
		}
		s.background = append(s.background, w)
		s.hiddenWorkers[pa.BotKey{MachineID: w.owner.MachineID, BotID: w.worker}] = true
		return nil
	})
}

func (s *snapshot) readBroker(ctx context.Context, tx *sql.Tx, since time.Time) error {
	var err error
	s.tasks, err = readJSON[brokerstate.Record](ctx, tx, `SELECT '','',json_remove(record,'$.instructions','$.result','$.delivery_notes')
		FROM broker_tasks WHERE COALESCE(json_extract(record,'$.kind'),'')<>'callback'
		AND json_type(record,'$.callback') IS NULL AND updated_at>=? ORDER BY created_at,id`, since.Unix())
	if err != nil {
		return err
	}
	s.roots, err = readJSON[model.RootAssignment](ctx, tx, `SELECT '','',json_remove(record,'$.assignment')
		FROM broker_root_assignments WHERE updated_at>=? ORDER BY created_at,id`, since.Unix())
	if err != nil {
		return err
	}
	if err := readRows(ctx, tx, `SELECT COALESCE(json_extract(payload,'$.report_id'),''),COALESCE(json_extract(payload,'$.root_assignment_id'),''),
		COALESCE(json_extract(payload,'$.landing_checkout'),''),COALESCE(json_extract(payload,'$.landed_commit'),''),
		COALESCE(json_extract(payload,'$.conversation'),''),subject,at
		FROM events WHERE kind='session.delivered' AND at>=? AND json_extract(payload,'$.conversation')<>''`,
		[]any{since.Unix()}, func(r *sql.Rows) error {
			var c delivery
			var at int64
			if err := r.Scan(&c.id, &c.assignment, &c.Repository, &c.SHA, &c.conversation, &c.terminal, &at); err != nil {
				return err
			}
			c.at = timestamp(at)
			s.reports = append(s.reports, c)
			return nil
		}); err != nil {
		return err
	}
	return readRows(ctx, tx, `SELECT session_id,repository,commit_sha,recorded_at FROM broker_root_landings
		WHERE recorded_at>=? AND target='main' AND remote='origin' AND remote_commit<>'' ORDER BY recorded_at,id`,
		[]any{since.Unix()}, func(r *sql.Rows) error {
			var a boardLanding
			if err := r.Scan(&a.session, &a.repository, &a.commit, &a.at); err != nil {
				return err
			}
			s.landings = append(s.landings, a)
			return nil
		})
}

func (s *snapshot) readAttention(ctx context.Context, tx *sql.Tx, since time.Time) error {
	if err := readRows(ctx, tx, `SELECT id,session,COALESCE(task_id,''),created_at FROM decisions WHERE created_at>=? ORDER BY created_at,id`,
		[]any{since.Unix()}, func(r *sql.Rows) error {
			var a decision
			if err := r.Scan(&a.id, &a.session, &a.task, &a.at); err != nil {
				return err
			}
			s.decisions = append(s.decisions, a)
			return nil
		}); err != nil {
		return err
	}
	return readRows(ctx, tx, `SELECT id,source_conversation,created_at FROM human_interventions
		WHERE created_at>=? AND kind IN ('answer','action','secret','browser','computer') ORDER BY created_at,id`,
		[]any{since.Unix()}, func(r *sql.Rows) error {
			var a note
			if err := r.Scan(&a.id, &a.source, &a.at); err != nil {
				return err
			}
			s.notes = append(s.notes, a)
			return nil
		})
}

func addFacts[T any](ctx context.Context, tx *sql.Tx, collection string, since time.Time, dst *[]record[T]) error {
	facts, err := readJSON[T](ctx, tx, `SELECT machine,bot,CASE collection
		WHEN 'Turns' THEN json_remove(CAST(data AS TEXT),'$.instructions','$.attempts')
		WHEN 'Messages' THEN json_remove(CAST(data AS TEXT),'$.text','$.attachments','$.files','$.exchange')
		WHEN 'Permissions' THEN json_remove(CAST(data AS TEXT),'$.options')
		WHEN 'WorkLinks' THEN json_remove(CAST(data AS TEXT),'$.report_files')
		END
		FROM project_assistant_bot_facts f WHERE collection=? AND CASE collection
		WHEN 'Messages' THEN unixepoch(json_extract(CAST(f.data AS TEXT),'$.at'))>=?
		WHEN 'Turns' THEN COALESCE(unixepoch(json_extract(CAST(f.data AS TEXT),'$.started_at')),?)>=?
		    OR json_extract(CAST(f.data AS TEXT),'$.state') IN ('queued','running')
		    OR EXISTS (
				SELECT 1 FROM project_assistant_bot_facts m
				WHERE m.machine=f.machine AND m.bot=f.bot AND m.collection='Messages'
				AND m.member=json_extract(CAST(f.data AS TEXT),'$.message_id')
				AND unixepoch(json_extract(CAST(m.data AS TEXT),'$.at'))>=?)
		WHEN 'WorkLinks' THEN COALESCE(unixepoch(json_extract(CAST(f.data AS TEXT),'$.finished_at')),?)>=?
		WHEN 'Permissions' THEN COALESCE(unixepoch(json_extract(CAST(f.data AS TEXT),'$.expires_at')),?)>=?
		END`, collection, since.Unix(), since.Unix(), since.Unix(), since.Unix(), since.Unix(), since.Unix(), since.Unix(), since.Unix())
	*dst = append(*dst, facts...)
	return err
}

func readJSON[T any](ctx context.Context, tx *sql.Tx, query string, args ...any) ([]record[T], error) {
	var out []record[T]
	err := readRows(ctx, tx, query, args, func(r *sql.Rows) error {
		var row record[T]
		var data []byte
		if err := r.Scan(&row.key.MachineID, &row.key.BotID, &data); err != nil {
			return err
		}
		if err := json.Unmarshal(data, &row.val); err != nil {
			return fmt.Errorf("work metrics source data: %w", err)
		}
		out = append(out, row)
		return nil
	})
	return out, err
}

func readRows(ctx context.Context, tx *sql.Tx, query string, args []any, visit func(*sql.Rows) error) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := visit(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
