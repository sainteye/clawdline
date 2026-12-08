package projectassistantstore

import (
	"context"
	"database/sql"
	"iter"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

var _ app.WorkLinkLookupRepository = (*Store)(nil)

// A work link counts as active until it fails, completes, lands or becomes
// unknown; a background task until it reaches a terminal turn state. Keep the
// SQL fragments below in step with these.
const (
	activeWorkLinkStatesSQL     = `('accepted','waiting_for_person','awaiting_dispatcher','executing')`
	activeBackgroundStatesSQL   = `('waiting','active')`
	dispatchedWorkLinkStatesSQL = `('accepted','waiting_for_person','awaiting_dispatcher','executing','completed','failed')`
)

var (
	backgroundWorkerTurnStateSQL = `json_extract(` + factValueSQL(factTurns, "b", `json_extract(CAST(b.data AS TEXT),'$.Conversation.active_turn_id')`) + `,'$.state')`
	backgroundWorkCountsSQL      = `count(*) FILTER (WHERE t.state='active' AND ` + backgroundWorkerTurnStateSQL + ` IS NOT NULL),
		count(*) FILTER (WHERE t.state='waiting' OR (` + backgroundWorkerTurnStateSQL + ` IS NULL AND t.state='active')),
		count(*) FILTER (WHERE ` + backgroundWorkerTurnStateSQL + `='waiting_permission')`
	backgroundWorkFromSQL = ` FROM project_assistant_background_tasks t
		LEFT JOIN project_assistant_bots b ON t.state='active' AND t.worker=b.bot AND t.machine=b.machine
		WHERE t.state IN ` + activeBackgroundStatesSQL + ` AND json_extract(CAST(t.data AS TEXT),'$.discovery') IS NULL`
)

func activeWorkLink(state pa.WorkState) bool {
	switch state {
	case pa.WorkAccepted, pa.WorkWaitingForPerson, pa.WorkAwaitingDispatcher, pa.WorkExecuting:
		return true
	}
	return false
}

func activeWorkLinks(a aggregate) (n int64) {
	for _, link := range a.WorkLinks {
		if activeWorkLink(link.State) {
			n++
		}
	}
	return n
}

// countDispatchedWork counts the broker Sessions a Bot dispatched. Landed and
// unknown links are not counted; a finished link counts as delivered while
// its landing is owed (pa.WorkLink.Unsettled), with no time limit, and stops
// counting the moment the landing settles. The result is nil when nothing
// counts, so the field is absent.
func countDispatchedWork(links iter.Seq[pa.WorkLink]) *pa.DispatchedWork {
	var out pa.DispatchedWork
	for link := range links {
		switch link.State {
		case pa.WorkAccepted:
			out.Running++
		case pa.WorkExecuting:
			out.Running++
			out.Executing++
		case pa.WorkWaitingForPerson:
			out.NeedsYou++
		case pa.WorkAwaitingDispatcher:
			out.AwaitingDispatcher++
		default:
			if link.Unsettled() {
				out.Delivered++
			}
		}
	}
	if out == (pa.DispatchedWork{}) {
		return nil
	}
	return &out
}

// activeBackground reads every Bot's unfinished background tasks on one
// machine, or on all machines for an empty machine, in one query per page.
func activeBackground(ctx context.Context, r interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, machine string) (map[pa.BotKey]pa.BackgroundWork, error) {
	rows, err := r.QueryContext(ctx, `SELECT t.machine,t.bot,`+backgroundWorkCountsSQL+backgroundWorkFromSQL+
		` AND (?='' OR t.machine=?) GROUP BY t.machine,t.bot`, machine, machine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[pa.BotKey]pa.BackgroundWork{}
	for rows.Next() {
		var key pa.BotKey
		var work pa.BackgroundWork
		if err = rows.Scan(&key.MachineID, &key.BotID, &work.Working, &work.Waiting, &work.NeedsInput); err != nil {
			return nil, err
		}
		out[key] = work
	}
	return out, rows.Err()
}

// The SQL working count includes occupied workers waiting for approval.
func addRosterBackground(summary *pa.BotSummary, work pa.BackgroundWork) {
	total := work.Working + work.Waiting
	if total == 0 {
		return
	}
	summary.ActiveWork += total
	work.Working -= work.NeedsInput
	summary.BackgroundWork = &work
}

// noteBackgroundOwner records a roster change for the Bot that owns a
// background task whose state changed. The task lives in its own table and the
// worker is a hidden aggregate, so neither write would otherwise tell a live
// roster that the owner's active work changed.
func noteBackgroundOwner(ctx context.Context, tx *sql.Tx, owner pa.BotKey) error {
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_bots WHERE machine=? AND bot=? AND json_extract(CAST(data AS TEXT),'$.BackgroundOwner') IS NULL`, owner.MachineID, owner.BotID).Scan(&exists); err != nil || exists == 0 {
		return err
	}
	if err := replaceRosterChange(ctx, tx, owner); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO project_assistant_roster_changes(machine,bot,project,conversation,generation,binding,removed)
		SELECT machine,bot,json_extract(CAST(data AS TEXT),'$.Bot.project'),json_extract(CAST(data AS TEXT),'$.Conversation.id'),
			json_extract(CAST(data AS TEXT),'$.Conversation.generation'),json_extract(CAST(data AS TEXT),'$.Conversation.binding_id'),0
		FROM project_assistant_bots WHERE machine=? AND bot=? AND json_extract(CAST(data AS TEXT),'$.BackgroundOwner') IS NULL`,
		owner.MachineID, owner.BotID)
	return err
}

// WorkRepairStore runs read-side startup reconciliation queries for Bot work links.
type WorkRepairStore struct {
	reader *sql.DB
}

func NewWorkRepairStore(reader *sql.DB) *WorkRepairStore { return &WorkRepairStore{reader: reader} }

// SettledWorkRepairs finds existing projected links whose owner already
// settled the broker obligation. Older failed projections carry no retry row.
func (s *WorkRepairStore) SettledWorkRepairs(ctx context.Context, machine, after string) ([]string, error) {
	rows, err := s.reader.QueryContext(ctx, `
SELECT t.id
FROM project_assistant_bots b `+factJoinSQL(factWorkLinks, "w", "b")+`
JOIN broker_tasks t ON t.id=json_extract(w.value,'$.task_id')
WHERE b.machine=? AND t.id>? AND json_valid(t.record)
AND json_extract(t.record,'$.assistant_owner.fence.key.machine_id')=b.machine
AND json_extract(t.record,'$.assistant_owner.fence.key.bot_id')=b.bot
AND json_extract(t.record,'$.landing.state') IN ('landed','incorporated','abandoned','nothing_to_land')
AND json_extract(w.value,'$.state') IN ('completed','failed')
AND coalesce(json_extract(w.value,'$.landing'),'') NOT IN ('landed','incorporated','abandoned','nothing_to_land')
ORDER BY t.id LIMIT ?`, machine, after, pa.MaxPageRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// WorkLinkHolders returns up to pa.MaxPageRows Bots on machine that currently
// hold a projected WorkLink with ID workID, ordered strictly after bot id after.
func (s *Store) WorkLinkHolders(ctx context.Context, machine, workID, after string) ([]pa.BotKey, error) {
	if machine == "" || workID == "" {
		return nil, nil
	}
	rows, err := s.reader.QueryContext(ctx, `
SELECT bot
FROM project_assistant_bot_facts
WHERE machine=? AND collection=? AND member=? AND bot>?
ORDER BY bot
LIMIT ?`, machine, factWorkLinks, workID, after, pa.MaxPageRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []pa.BotKey
	for rows.Next() {
		var bot string
		if err := rows.Scan(&bot); err != nil {
			return nil, err
		}
		keys = append(keys, pa.BotKey{MachineID: machine, BotID: bot})
	}
	return keys, rows.Err()
}

// AffectedBotWorkRepairs finds Bot-owned broker tasks for active Bots on
// machine that still need projection or review reconciliation:
//  1. missing WorkLink projection (work_not_persisted),
//  2. WorkLink behind the broker's terminal state or report round,
//  3. WorkLink present with a non-empty result_message_id missing from Messages,
//  4. task owing a review turn (or open main-chat peer review) whose per-round
//     review receipt has not been recorded yet and whose delivery did not
//     succeed normally (e.g. failed pa_scope_denied, superseded before review,
//     or crashed between projection and review scheduling).
//
// Once projection, result message, and review receipt exist, the task is no
// longer returned on subsequent startups.
func (s *WorkRepairStore) AffectedBotWorkRepairs(ctx context.Context, machine, after string) ([]string, error) {
	const reviewKeySQL = `CASE WHEN coalesce(json_extract(t.record,'$.result.report_round'),0)>0 ` +
		`THEN '` + pa.WorkCompletionPrefix + `' || t.id || '/report/' || CAST(json_extract(t.record,'$.result.report_round') AS TEXT) ` +
		`ELSE '` + pa.WorkCompletionPrefix + `' || t.id END`
	const owesReviewSQL = `(
		(t.state='briefed'
			AND coalesce(json_extract(t.record,'$.result.report_round'),0)>0
			AND json_extract(t.record,'$.result.report_round')=json_extract(t.record,'$.assistant_review.round')
			AND coalesce(json_extract(t.record,'$.assistant_review.pending'),'')='')
		OR (t.state IN ('success','failure','timeout','cancelled','spawn_failed')
			AND NOT (t.state='cancelled' AND coalesce(json_extract(t.record,'$.cancellation.by'),'') LIKE 'bot:%')
			AND coalesce(json_extract(t.record,'$.assistant_review.end_reason'),'') NOT IN ('closed','cancelled'))
	) AND (
		coalesce(json_extract(t.record,'$.assistant_owner.continue_on_completion'),0)=1
		OR coalesce(json_extract(CAST(b.data AS TEXT),'$.Bot.work_review'),'')<>'off'
	)`
	const originTurnReviewableSQL = `EXISTS (
		SELECT 1 FROM project_assistant_bot_facts ot
		WHERE ot.machine=b.machine AND ot.bot=b.bot AND ot.collection=?
		  AND ot.member=json_extract(t.record,'$.assistant_owner.turn_id')
		  AND json_extract(CAST(ot.data AS TEXT),'$.fence.conversation_id')=json_extract(CAST(b.data AS TEXT),'$.Conversation.id')
		  AND json_extract(CAST(ot.data AS TEXT),'$.fence.project.project_id')=json_extract(CAST(b.data AS TEXT),'$.Bot.project.project_id')
		  AND coalesce(json_extract(CAST(ot.data AS TEXT),'$.memory_revision'),0)>=coalesce(json_extract(CAST(b.data AS TEXT),'$.Memory.forgotten_through'),0)
		  AND (
			json_extract(CAST(ot.data AS TEXT),'$.state') IN ('succeeded','running','waiting_permission','unknown')
			OR (json_extract(CAST(ot.data AS TEXT),'$.state')='failed'
				AND json_extract(CAST(ot.data AS TEXT),'$.failure.code')='` + string(pa.ExecutionEffectUnknown) + `')
			OR (json_extract(CAST(ot.data AS TEXT),'$.state')='queued'
				AND coalesce(json_extract(CAST(ot.data AS TEXT),'$.restart_attempts'),0)>0)
		  )
	)`
	rows, err := s.reader.QueryContext(ctx, `
SELECT t.id
FROM broker_tasks t
JOIN project_assistant_bots b
  ON b.machine=json_extract(t.record,'$.assistant_owner.fence.key.machine_id')
 AND b.bot=json_extract(t.record,'$.assistant_owner.fence.key.bot_id')
LEFT JOIN project_assistant_bot_facts f
  ON f.machine=b.machine AND f.bot=b.bot AND f.collection=? AND f.member=t.id
WHERE b.machine=? AND t.id>? AND json_valid(t.record)
AND json_extract(t.record,'$.assistant_owner.fence.conversation_id')=json_extract(CAST(b.data AS TEXT),'$.Conversation.id')
AND json_extract(t.record,'$.assistant_owner.fence.project.project_id')=json_extract(CAST(b.data AS TEXT),'$.Bot.project.project_id')
AND (
	f.member IS NULL
	OR (
		t.state IN ('success','failure','timeout','cancelled','spawn_failed')
		AND json_extract(CAST(f.data AS TEXT),'$.state') IN `+activeWorkLinkStatesSQL+`
	)
	OR (
		coalesce(json_extract(t.record,'$.result.report_round'),0)>0
		AND (
			json_extract(CAST(f.data AS TEXT),'$.state') IN ('accepted','waiting_for_person','executing')
			OR coalesce(json_extract(CAST(f.data AS TEXT),'$.report_round'),0)<json_extract(t.record,'$.result.report_round')
		)
	)
	OR (
		coalesce(json_extract(CAST(f.data AS TEXT),'$.result_message_id'),'')<>''
		AND NOT EXISTS (
			SELECT 1 FROM project_assistant_bot_facts m
			WHERE m.machine=b.machine AND m.bot=b.bot AND m.collection=?
			  AND m.member=json_extract(CAST(f.data AS TEXT),'$.result_message_id')
		)
	)
	OR (
		`+owesReviewSQL+`
		AND `+originTurnReviewableSQL+`
		AND NOT EXISTS (
			SELECT 1 FROM project_assistant_receipts r
			WHERE r.machine=b.machine AND r.bot=b.bot AND r.operation=?
			  AND r.command_key=`+reviewKeySQL+`
		)
		AND NOT EXISTS (
			SELECT 1 FROM outbox o
			WHERE o.kind='bot.work.completed' AND o.subject=t.id
			  AND o.state='failed' AND o.outcome IN ('`+string(pa.Revoked)+`','`+string(pa.ContextStale)+`')
		)
		AND (
			EXISTS (
				SELECT 1 FROM outbox o
				WHERE o.kind='bot.work.completed' AND o.subject=t.id
				  AND (o.state='failed' OR o.outcome='work_report_superseded')
			)
			OR EXISTS (
				SELECT 1 FROM project_assistant_exchanges ex
				WHERE ex.machine=b.machine AND ex.target=b.bot AND ex.working=1 AND ex.follow_up_work_id=t.id
			)
			OR NOT EXISTS (
				SELECT 1 FROM outbox o
				WHERE o.kind='bot.work.completed' AND o.subject=t.id AND o.state='done'
				  AND o.outcome IN ('bot_work_report_delivered','bot_work_completion_delivered')
			)
		)
	)
)
ORDER BY t.id LIMIT ?`, factWorkLinks, machine, after, factMessages, factTurns, string(pa.SendOperation), pa.MaxPageRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ClosedRootWorkRepairs finds Bot-opened Root Assignments that have already
// closed, failed, or delivered while any Bot on the same machine still holds
// an active WorkLink (or an unsettled non-owner completed WorkLink) for them.
func (s *WorkRepairStore) ClosedRootWorkRepairs(ctx context.Context, machine, after string) ([]string, error) {
	rows, err := s.reader.QueryContext(ctx, `
SELECT DISTINCT r.id
FROM project_assistant_bots b `+factJoinSQL(factWorkLinks, "w", "b")+`
JOIN broker_root_assignments r ON r.id=json_extract(w.value,'$.task_id')
WHERE b.machine=? AND r.id>? AND json_valid(r.record)
AND json_extract(r.record,'$.bot_owner.fence.key.machine_id')=b.machine
AND (
	json_extract(w.value,'$.state') IN `+activeWorkLinkStatesSQL+`
	OR (
		json_extract(r.record,'$.bot_owner.fence.key.bot_id')<>b.bot
		AND json_extract(w.value,'$.state')='completed'
		AND coalesce(json_extract(w.value,'$.landing'),'') NOT IN ('landed','incorporated','abandoned','nothing_to_land')
	)
)
AND (
	json_extract(r.record,'$.closure') IS NOT NULL
	OR json_extract(r.record,'$.state')='failed'
	OR coalesce(json_extract(r.record,'$.bot_owner.delivered_at'),0)>0
)
ORDER BY r.id LIMIT ?`, machine, after, pa.MaxPageRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
