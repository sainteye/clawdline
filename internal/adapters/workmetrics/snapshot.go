// Package workmetrics reads local, retained facts without changing their stores.
package workmetrics

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/workmetrics"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type record[T any] struct {
	key pa.BotKey
	val T
}

type snapshot struct {
	turns       []record[pa.Turn]
	messages    []record[pa.Message]
	permissions []record[pa.PermissionOffer]
	work        []record[pa.WorkLink]
	offeredAt   map[ref]time.Time
	exchanges   []record[pa.Exchange]
	tasks       []record[orchestrator.Record]
	roots       []record[orchestrator.RootAssignment]
	reports     map[string]delivery
	landings    []boardLanding
	decisions   []decision
	notes       []note
}

type delivery struct {
	workmetrics.Commit
	conversation string
	at           time.Time
}

type boardLanding struct {
	work, repository, commit string
	at                       int64
}

type decision struct {
	id, session, work, task string
	at                      int64
}

type note struct {
	id, source, target, terminal string
	at                           int64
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
	s := snapshot{offeredAt: map[ref]time.Time{}, reports: map[string]delivery{}}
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
	WHERE e.kind IN ('message_created','turn_updated','permission_offered','permission_answered','work_updated')
	AND (e.kind<>'message_created' OR unixepoch(json_extract(e.data,'$.message.at'))>=?)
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
		ORDER BY machine,id`)
	return err
}

func (s *snapshot) readBroker(ctx context.Context, tx *sql.Tx, since time.Time) error {
	var err error
	s.tasks, err = readJSON[orchestrator.Record](ctx, tx, `SELECT '','',json_remove(record,'$.instructions','$.result','$.delivery_notes')
		FROM broker_tasks WHERE COALESCE(json_extract(record,'$.kind'),'')<>'callback'
		AND json_type(record,'$.callback') IS NULL AND updated_at>=? ORDER BY created_at,id`, since.Unix())
	if err != nil {
		return err
	}
	s.roots, err = readJSON[orchestrator.RootAssignment](ctx, tx, `SELECT '','',json_remove(record,'$.assignment')
		FROM broker_root_assignments WHERE updated_at>=? ORDER BY created_at,id`, since.Unix())
	if err != nil {
		return err
	}
	if err := readRows(ctx, tx, `SELECT json_extract(payload,'$.report_id'),COALESCE(json_extract(payload,'$.landing_checkout'),''),COALESCE(json_extract(payload,'$.landed_commit'),''),COALESCE(json_extract(payload,'$.conversation'),''),at
		FROM events WHERE kind='session.delivered' AND at>=? AND json_extract(payload,'$.report_id')<>''`,
		[]any{since.Unix()}, func(r *sql.Rows) error {
			var id string
			var c delivery
			var at int64
			if err := r.Scan(&id, &c.Repository, &c.SHA, &c.conversation, &at); err != nil {
				return err
			}
			c.at = timestamp(at)
			s.reports[id] = c
			return nil
		}); err != nil {
		return err
	}
	return readRows(ctx, tx, `SELECT work_id,repository,commit_sha,recorded_at FROM broker_root_landings
		WHERE recorded_at>=? AND target='main' AND remote='origin' AND remote_commit<>'' ORDER BY recorded_at,id`,
		[]any{since.Unix()}, func(r *sql.Rows) error {
			var a boardLanding
			if err := r.Scan(&a.work, &a.repository, &a.commit, &a.at); err != nil {
				return err
			}
			s.landings = append(s.landings, a)
			return nil
		})
}

func (s *snapshot) readAttention(ctx context.Context, tx *sql.Tx, since time.Time) error {
	if err := readRows(ctx, tx, `SELECT id,session,work_id,COALESCE(task_id,''),created_at FROM decisions WHERE created_at>=? ORDER BY created_at,id`,
		[]any{since.Unix()}, func(r *sql.Rows) error {
			var a decision
			if err := r.Scan(&a.id, &a.session, &a.work, &a.task, &a.at); err != nil {
				return err
			}
			s.decisions = append(s.decisions, a)
			return nil
		}); err != nil {
		return err
	}
	return readRows(ctx, tx, `SELECT id,source_conversation,target_conversation,target_session,created_at FROM human_interventions
		WHERE created_at>=? AND kind IN ('answer','action','secret','browser','computer') ORDER BY created_at,id`,
		[]any{since.Unix()}, func(r *sql.Rows) error {
			var a note
			if err := r.Scan(&a.id, &a.source, &a.target, &a.terminal, &a.at); err != nil {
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
		FROM project_assistant_bot_facts WHERE collection=?
		AND (collection<>'Messages' OR unixepoch(json_extract(CAST(data AS TEXT),'$.at'))>=?)
		ORDER BY machine,bot,ord`, collection, since.Unix())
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
