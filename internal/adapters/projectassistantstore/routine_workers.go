package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// AdmitRoutineTask enqueues an isolated routine run into the Bot's routine
// background queue without occupying the main conversation or setting TurnID
// (so webhook coalescing continues until a worker actually starts).
func (s *Store) AdmitRoutineTask(ctx context.Context, command pa.Command, runID string, now time.Time) (pa.BackgroundTask, error) {
	if command.Operation != pa.DispatchOperation || runID == "" || now.IsZero() {
		return pa.BackgroundTask{}, failure(pa.Invalid, "routine_background_admission")
	}
	unlock := s.lock(command.Key)
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return pa.BackgroundTask{}, err
	}
	defer tx.Rollback()
	if prior, err := receipt(ctx, tx, command); err != nil {
		return pa.BackgroundTask{}, err
	} else if prior != nil {
		return readBackgroundTask(ctx, tx, command.Key, prior.ResourceID)
	}
	a, err := load(ctx, tx, command.Key)
	if err != nil {
		return pa.BackgroundTask{}, err
	}
	if a.BackgroundOwner != nil {
		return pa.BackgroundTask{}, failure(pa.ScopeDenied, "background_worker")
	}
	run, err := readRoutineRunTx(ctx, tx, command.Key, runID)
	if err != nil {
		return pa.BackgroundTask{}, err
	}
	if run.State != pa.TurnQueued || run.TurnID != "" {
		return pa.BackgroundTask{}, failure(pa.StaleVersion, "routine_run")
	}
	if run.TaskID != "" {
		return readBackgroundTask(ctx, tx, command.Key, run.TaskID)
	}
	d, err := readRoutineDefinitionTx(ctx, tx, command.Key, run.RoutineID)
	if err != nil {
		return pa.BackgroundTask{}, err
	}
	if d.FollowUp {
		return pa.BackgroundTask{}, failure(pa.ScopeDenied, "follow_up_run")
	}
	if d.Deleted || !d.Enabled && run.Source != "test" {
		return pa.BackgroundTask{}, failure(pa.Revoked, "routine_paused")
	}
	if run.Source == "webhook" && run.MemoryRevision < a.Memory.ForgottenThrough {
		return pa.BackgroundTask{}, failure(pa.ContextStale, "routine_event_forgotten")
	}
	blocked, err := routineHasBlockingRunTx(ctx, tx, command.Key, d.ID, run.ID)
	if err != nil {
		return pa.BackgroundTask{}, err
	}
	if blocked {
		return pa.BackgroundTask{}, failure(pa.StaleVersion, "routine_busy")
	}
	if err = checkRoutineBackgroundWaitingTx(ctx, tx, command.Key); err != nil {
		return pa.BackgroundTask{}, err
	}
	task := pa.BackgroundTask{
		ID:        pa.RoutineBackgroundTaskID(run.ID),
		Routine:   &pa.RoutineTask{RoutineID: d.ID, RoutineRunID: run.ID},
		Fence:     aggregateFence(a),
		Title:     d.Name,
		Brief:     d.Name,
		CreatedAt: now,
	}
	data, err := json.Marshal(task)
	if err != nil {
		return pa.BackgroundTask{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO project_assistant_background_tasks(machine,bot,task,data) VALUES(?,?,?,?)`,
		command.Key.MachineID, command.Key.BotID, task.ID, data); err != nil {
		return pa.BackgroundTask{}, err
	}
	run.TaskID = task.ID
	if err = saveRoutineRunTx(ctx, tx, run); err != nil {
		return pa.BackgroundTask{}, err
	}
	if err = writeReceipt(ctx, tx, pa.Receipt{ID: task.ID, Command: command, State: pa.EffectAccepted, ResourceID: task.ID}); err != nil {
		return pa.BackgroundTask{}, err
	}
	if err = noteBackgroundOwner(ctx, tx, command.Key); err != nil {
		return pa.BackgroundTask{}, err
	}
	if err = s.commitRoster(ctx, tx, command.Key.MachineID); err != nil {
		return pa.BackgroundTask{}, err
	}
	return task, nil
}

// StartRoutineBackgroundTask claims one ready isolated routine worker slot for
// key and starts its worker aggregate atomically, independent of parent chat
// activity and delegated background concurrency.
func (s *Store) StartRoutineBackgroundTask(ctx context.Context, key pa.BotKey, now time.Time) (pa.BotKey, error) {
	unlock := s.lock(key)
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return pa.BotKey{}, err
	}
	defer tx.Rollback()
	parent, err := load(ctx, tx, key)
	if err != nil {
		return pa.BotKey{}, err
	}
	if parent.BackgroundOwner != nil {
		return pa.BotKey{}, nil
	}
	worker, mutated, err := startRoutineBackgroundTaskTx(ctx, tx, parent, now)
	if err != nil {
		return pa.BotKey{}, err
	}
	if !mutated {
		return pa.BotKey{}, nil
	}
	return worker, s.commitRoster(ctx, tx, key.MachineID)
}

func checkRoutineBackgroundWaitingTx(ctx context.Context, tx *sql.Tx, key pa.BotKey) error {
	var waiting int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_background_tasks
		WHERE machine=? AND bot=? AND state='waiting' AND json_extract(CAST(data AS TEXT),'$.routine') IS NOT NULL`,
		key.MachineID, key.BotID).Scan(&waiting); err != nil {
		return err
	}
	if waiting >= pa.MaxRoutineBackgroundPending {
		return failure(pa.CapacityFull, "routine_background_waiting")
	}
	return nil
}

func readRoutineDefinitionTx(ctx context.Context, tx *sql.Tx, key pa.BotKey, id string) (pa.Routine, error) {
	var raw []byte
	var d pa.Routine
	err := tx.QueryRowContext(ctx, `SELECT data FROM project_assistant_routines WHERE machine=? AND bot=? AND id=?`,
		key.MachineID, key.BotID, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return d, failure(pa.NotFound, "routine")
	}
	if err == nil {
		err = json.Unmarshal(raw, &d)
	}
	return d, err
}

func readRoutineRunTx(ctx context.Context, tx *sql.Tx, key pa.BotKey, id string) (pa.RoutineRun, error) {
	var raw []byte
	var run pa.RoutineRun
	err := tx.QueryRowContext(ctx, `SELECT data FROM project_assistant_routine_runs WHERE machine=? AND bot=? AND id=?`,
		key.MachineID, key.BotID, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return run, failure(pa.NotFound, "routine_run")
	}
	if err == nil {
		err = json.Unmarshal(raw, &run)
	}
	return run, err
}

func saveRoutineRunTx(ctx context.Context, tx *sql.Tx, run pa.RoutineRun) error {
	raw, err := json.Marshal(run)
	if err != nil {
		return err
	}
	finished := ""
	if run.FinishedAt != nil {
		finished = run.FinishedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO project_assistant_routine_runs(machine,bot,id,routine,state,published,finished,data) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(machine,bot,id) DO UPDATE SET state=excluded.state,published=excluded.published,finished=excluded.finished,data=excluded.data`,
		run.Key.MachineID, run.Key.BotID, run.ID, run.RoutineID, run.State, run.Published, finished, raw)
	return err
}

func routineHasBlockingRunTx(ctx context.Context, tx *sql.Tx, key pa.BotKey, routineID, excludeRunID string) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT data FROM project_assistant_routine_runs
		WHERE machine=? AND bot=? AND routine=? AND id<>? AND state IN ('running','unknown','queued')`,
		key.MachineID, key.BotID, routineID, excludeRunID)
	if err != nil {
		return false, err
	}
	var unknownRuns []pa.RoutineRun
	for rows.Next() {
		var raw []byte
		var r pa.RoutineRun
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return false, err
		}
		if err = json.Unmarshal(raw, &r); err != nil {
			rows.Close()
			return false, err
		}
		if r.State == pa.TurnRunning || (r.State == pa.TurnQueued && r.TurnID != "") || (r.State == pa.TurnUnknown && r.TurnID == "") {
			rows.Close()
			return true, nil
		}
		if r.State == pa.TurnUnknown {
			unknownRuns = append(unknownRuns, r)
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return false, err
	}
	rows.Close()
	// RoutineRun.State stays TurnUnknown as immutable provenance; only an
	// unresolved TurnUnknown on the owning parent or worker still blocks.
	for _, r := range unknownRuns {
		unresolved, err := routineRunUnresolvedUnknownTx(ctx, tx, key, r)
		if err != nil || unresolved {
			return unresolved, err
		}
	}
	return false, nil
}

func routineRunUnresolvedUnknownTx(ctx context.Context, tx *sql.Tx, key pa.BotKey, r pa.RoutineRun) (bool, error) {
	if r.State != pa.TurnUnknown {
		return false, nil
	}
	if r.TurnID == "" {
		return true, nil
	}
	target := key.BotID
	if r.WorkerBotID != "" {
		target = r.WorkerBotID
	}
	var state, field sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT
		json_extract(CAST(data AS TEXT),'$.state'),
		coalesce(json_extract(CAST(data AS TEXT),'$.failure.field'),'')
		FROM project_assistant_bot_facts
		WHERE machine=? AND bot=? AND collection=? AND member=?`,
		key.MachineID, target, factTurns, r.TurnID).Scan(&state, &field)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return pa.RoutineUnknownStateUnresolved(pa.TurnState(state.String), field.String), nil
}

func routineHasUnresolvedUnknownTx(ctx context.Context, tx *sql.Tx, key pa.BotKey, routineID string) (bool, error) {
	var blocked bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1
		FROM project_assistant_routine_runs r
		WHERE r.machine=?1 AND r.bot=?2 AND r.routine=?3 AND r.state='unknown'
		AND (
			coalesce(json_extract(CAST(r.data AS TEXT),'$.turn_id'),'')=''
			OR NOT EXISTS (
				SELECT 1 FROM project_assistant_bot_facts t
				WHERE t.machine=r.machine
				AND t.bot=CASE
					WHEN coalesce(json_extract(CAST(r.data AS TEXT),'$.worker_bot_id'),'')<>''
					THEN json_extract(CAST(r.data AS TEXT),'$.worker_bot_id')
					ELSE r.bot
				END
				AND t.collection=?4
				AND t.member=json_extract(CAST(r.data AS TEXT),'$.turn_id')
			)
			OR EXISTS (
				SELECT 1 FROM project_assistant_bot_facts t
				WHERE t.machine=r.machine
				AND t.bot=CASE
					WHEN coalesce(json_extract(CAST(r.data AS TEXT),'$.worker_bot_id'),'')<>''
					THEN json_extract(CAST(r.data AS TEXT),'$.worker_bot_id')
					ELSE r.bot
				END
				AND t.collection=?4
				AND t.member=json_extract(CAST(r.data AS TEXT),'$.turn_id')
				AND json_extract(CAST(t.data AS TEXT),'$.state')='unknown'
				AND coalesce(json_extract(CAST(t.data AS TEXT),'$.failure.field'),'')<>?5
			)
		)
	)`, key.MachineID, key.BotID, routineID, factTurns, pa.RoutineRestartInterrupted).Scan(&blocked)
	return blocked, err
}

func routineWorkerAvailableTx(ctx context.Context, tx *sql.Tx, key pa.BotKey, workerBotID string) (bool, error) {
	if workerBotID == "" {
		return false, nil
	}
	var exists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM project_assistant_bots WHERE machine=? AND bot=?
	)`, key.MachineID, workerBotID).Scan(&exists)
	return exists, err
}

func startRoutineBackgroundTaskTx(ctx context.Context, tx *sql.Tx, parent aggregate, now time.Time) (pa.BotKey, bool, error) {
	key := parent.Bot.Key
	var active int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_background_tasks
		WHERE machine=? AND bot=? AND state='active' AND json_extract(CAST(data AS TEXT),'$.routine') IS NOT NULL`,
		key.MachineID, key.BotID).Scan(&active); err != nil {
		return pa.BotKey{}, false, err
	}
	if active >= pa.MaxRoutineBackgroundThreads {
		return pa.BotKey{}, false, nil
	}
	type waitingRow struct {
		id     string
		worker string
		data   []byte
	}
	rows, err := tx.QueryContext(ctx, `SELECT task,worker,data FROM project_assistant_background_tasks
		WHERE machine=? AND bot=? AND state='waiting' AND json_extract(CAST(data AS TEXT),'$.routine') IS NOT NULL
		ORDER BY order_id`, key.MachineID, key.BotID)
	if err != nil {
		return pa.BotKey{}, false, err
	}
	var candidates []waitingRow
	for rows.Next() {
		var row waitingRow
		if err = rows.Scan(&row.id, &row.worker, &row.data); err != nil {
			rows.Close()
			return pa.BotKey{}, false, err
		}
		candidates = append(candidates, row)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return pa.BotKey{}, false, err
	}

	mutated := false
	for _, cand := range candidates {
		var task pa.BackgroundTask
		if err = json.Unmarshal(cand.data, &task); err != nil {
			return pa.BotKey{}, mutated, err
		}
		if task.Routine == nil || task.Fence.Key != parent.Bot.Key || task.Fence.Project != parent.Bot.Project || task.Fence.ConversationID != parent.Conversation.ID {
			return pa.BotKey{}, mutated, failure(pa.ScopeDenied, "background_parent")
		}
		run, err := readRoutineRunTx(ctx, tx, key, task.Routine.RoutineRunID)
		if err != nil {
			if pa.Code(err) == pa.NotFound {
				if _, e := tx.ExecContext(ctx, `UPDATE project_assistant_background_tasks SET state='cancelled', ended_at=? WHERE machine=? AND bot=? AND task=?`, now, key.MachineID, key.BotID, task.ID); e != nil {
					return pa.BotKey{}, mutated, e
				}
				mutated = true
				continue
			}
			return pa.BotKey{}, mutated, err
		}
		d, defErr := readRoutineDefinitionTx(ctx, tx, key, task.Routine.RoutineID)
		stale := defErr != nil && pa.Code(defErr) == pa.NotFound ||
			defErr == nil && (d.Deleted || !d.Enabled && run.Source != "test") ||
			(run.Source == "webhook" && run.MemoryRevision < parent.Memory.ForgottenThrough) ||
			run.State != pa.TurnQueued
		if defErr != nil && pa.Code(defErr) != pa.NotFound {
			return pa.BotKey{}, mutated, defErr
		}
		if stale {
			if _, err = tx.ExecContext(ctx, `UPDATE project_assistant_background_tasks SET state='cancelled', ended_at=? WHERE machine=? AND bot=? AND task=?`, now, key.MachineID, key.BotID, task.ID); err != nil {
				return pa.BotKey{}, mutated, err
			}
			if run.State == pa.TurnQueued {
				run.State = pa.TurnCancelled
				run.NotStartedProved = false
				at := now
				run.FinishedAt = &at
				run.Published = true
				if err = saveRoutineRunTx(ctx, tx, run); err != nil {
					return pa.BotKey{}, mutated, err
				}
			}
			if err = noteBackgroundOwner(ctx, tx, key); err != nil {
				return pa.BotKey{}, mutated, err
			}
			mutated = true
			continue
		}
		if run.NotBefore.After(now) {
			continue
		}
		blocked, err := routineHasBlockingRunTx(ctx, tx, key, d.ID, run.ID)
		if err != nil {
			return pa.BotKey{}, mutated, err
		}
		if blocked {
			continue
		}
		var worker pa.BotKey
		if cand.worker != "" {
			worker = pa.BotKey{MachineID: key.MachineID, BotID: cand.worker}
			w, err := load(ctx, tx, worker)
			if err != nil {
				return pa.BotKey{}, mutated, err
			}
			if cand.worker != backgroundWorkerID(task.ID) || w.BackgroundOwner == nil || *w.BackgroundOwner != key || w.Conversation.ID != task.ID || w.Bot.Project != task.Fence.Project {
				return pa.BotKey{}, mutated, failure(pa.ScopeDenied, "background_worker")
			}
		} else {
			worker, err = createRoutineBackgroundWorker(ctx, tx, parent, task, d, run, now)
			if err != nil {
				return pa.BotKey{}, mutated, err
			}
		}
		if _, err = tx.ExecContext(ctx, `UPDATE project_assistant_background_tasks SET state='active', worker=?, started_at=coalesce(started_at,?), ended_at=NULL WHERE machine=? AND bot=? AND task=?`,
			worker.BotID, now, key.MachineID, key.BotID, task.ID); err != nil {
			return pa.BotKey{}, mutated, err
		}
		if err = noteBackgroundOwner(ctx, tx, key); err != nil {
			return pa.BotKey{}, mutated, err
		}
		return worker, true, nil
	}
	return pa.BotKey{}, mutated, nil
}

func createRoutineBackgroundWorker(ctx context.Context, tx *sql.Tx, parent aggregate, task pa.BackgroundTask, d pa.Routine, run pa.RoutineRun, now time.Time) (pa.BotKey, error) {
	bot := parent.Bot
	bot.Key.BotID = backgroundWorkerID(task.ID)
	bot.ConversationID = task.ID
	bot.Version = 1
	bot.CreatedAt, bot.UpdatedAt = now, now
	bot.Hidden, bot.ManageTeam, bot.Lead = true, false, false
	bot.CreatedBy = nil
	bot.ComputerEnabled, bot.ComputerAllowedApps = false, nil

	fence := pa.Fence{Key: bot.Key, Project: bot.Project, ConversationID: bot.ConversationID, BindingID: task.ID + "-binding", Generation: 1}
	memory := projectMemoryRevision(parent.Memory, bot.Key)
	if memory.Revision < 1 {
		memory = pa.MemoryRevision{Key: bot.Key, Project: bot.Project, Revision: 1}
	}
	binding := pa.ExecutionBinding{
		Fence:               fence,
		Agent:               bot.Agent,
		LoginProfile:        bot.LoginProfile,
		MemoryRevision:      memory.Revision,
		ForgottenThrough:    memory.ForgottenThrough,
		InstructionRevision: bot.Instructions.Revision,
	}
	turnID := "routine-turn-" + run.ID
	msgID := "routine-notice-" + run.ID
	turn := pa.Turn{
		ID:             turnID,
		RoutineRunID:   run.ID,
		MessageID:      msgID,
		Fence:          fence,
		IdempotencyKey: "routine-" + run.ID,
		State:          pa.TurnQueued,
	}
	message := pa.Message{
		ID:     msgID,
		Seq:    1,
		TurnID: turn.ID,
		Fence:  fence,
		Kind:   pa.NoticeMessage,
		Text:   d.Name,
		At:     now,
	}
	worker := aggregate{
		BackgroundOwner: &parent.Bot.Key,
		Bot:             bot,
		Conversation: pa.Conversation{
			Key: bot.Key, ID: bot.ConversationID, BindingID: fence.BindingID, Generation: fence.Generation,
			LastMessageSeq: 1, Version: 1, MemoryRevision: memory.Revision,
		},
		Turns:       map[string]pa.Turn{turn.ID: turn},
		Bindings:    map[string]pa.ExecutionBinding{fence.BindingID: binding},
		Messages:    []pa.Message{message},
		Permissions: map[string]pa.PermissionOffer{},
		WorkLinks:   map[string]pa.WorkLink{},
		Memory:      memory,
		Entries:     map[string]pa.MemoryEntry{},
		ReadCursors: map[string]pa.ReadCursor{},
	}
	if err := validateAggregate(worker); err != nil {
		return pa.BotKey{}, err
	}
	if err := persist(ctx, tx, worker, 0); err != nil {
		return pa.BotKey{}, err
	}
	for _, event := range []pa.Event{
		{Version: pa.ContractVersion, ID: message.ID, Fence: turn.Fence, At: now, Kind: pa.MessageCreated, Message: &message},
		{Version: pa.ContractVersion, ID: task.ID + "-worker-queued", Fence: turn.Fence, At: now, Kind: pa.TurnUpdated, Turn: &turn},
	} {
		if _, err := appendEvent(ctx, tx, worker, event); err != nil {
			return pa.BotKey{}, err
		}
	}
	run.TaskID = task.ID
	run.WorkerBotID = bot.Key.BotID
	run.TurnID = turn.ID
	if err := saveRoutineRunTx(ctx, tx, run); err != nil {
		return pa.BotKey{}, err
	}
	return worker.Bot.Key, nil
}

// mirrorRoutinePublicationTx mirrors explicit assistant messages/outputs
// authored by a routine worker into its parent Bot's main chat within the same
// SQLite transaction (no nested s.lock), using deterministic IDs for idempotency.
func mirrorRoutinePublicationTx(ctx context.Context, tx *sql.Tx, owner pa.BotKey, task pa.BackgroundTask, workerMsgs []pa.Message) error {
	if task.Routine == nil || len(workerMsgs) == 0 {
		return nil
	}
	var toMirror []pa.Message
	for _, msg := range workerMsgs {
		if msg.Kind == pa.AssistantMessage && (msg.Text != "" || msg.Output != nil) {
			toMirror = append(toMirror, msg)
		}
	}
	if len(toMirror) == 0 {
		return nil
	}
	parent, err := load(ctx, tx, owner)
	if err != nil {
		return err
	}
	if task.Fence.Project != parent.Bot.Project || task.Fence.ConversationID != parent.Conversation.ID {
		return failure(pa.ScopeDenied, "routine_publication_parent")
	}
	existing := map[string]bool{}
	for _, m := range parent.Messages {
		existing[m.ID] = true
	}
	expected := parent.Bot.Version
	added := false
	for _, msg := range toMirror {
		mirrorID := "routine-pub-" + task.Routine.RoutineRunID + "-" + msg.ID
		if existing[mirrorID] {
			continue
		}
		parent.Conversation.LastMessageSeq++
		parent.Conversation.Version++
		parent.Bot.Version++
		parent.Bot.UpdatedAt = msg.At
		mirrored := pa.Message{
			ID:          mirrorID,
			Fence:       aggregateFence(parent),
			Seq:         parent.Conversation.LastMessageSeq,
			Kind:        pa.AssistantMessage,
			Text:        msg.Text,
			Output:      msg.Output,
			Attachments: msg.Attachments,
			At:          msg.At,
			ForPerson:   msg.ForPerson,
		}
		if mirrored.ForPerson == nil && (mirrored.Output == nil || !mirrored.Output.Quiet) {
			mirrored.ForPerson = pa.ForPersonFlag(true)
		}
		parent.Messages = append(parent.Messages, mirrored)
		if err = validateAggregate(parent); err != nil {
			return err
		}
		if _, err = appendEvent(ctx, tx, parent, pa.Event{
			Version: pa.ContractVersion, ID: mirrored.ID, Fence: mirrored.Fence,
			At: mirrored.At, Kind: pa.MessageCreated, Message: &mirrored,
		}); err != nil {
			return err
		}
		added = true
	}
	if !added {
		return nil
	}
	return persist(ctx, tx, parent, expected)
}

func routineAlreadyMirroredTx(ctx context.Context, tx *sql.Tx, owner pa.BotKey, runID string) (bool, error) {
	prefix := "routine-pub-" + runID + "-"
	var count int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_bot_facts
		WHERE machine=? AND bot=? AND collection='Messages' AND member LIKE ?`,
		owner.MachineID, owner.BotID, prefix+"%").Scan(&count)
	return count > 0, err
}

func cancelWaitingRoutineTasksTx(ctx context.Context, tx *sql.Tx, key pa.BotKey, routineID string, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT task, data FROM project_assistant_background_tasks
		WHERE machine=? AND bot=? AND state='waiting' AND json_extract(CAST(data AS TEXT),'$.routine.routine_id')=?`,
		key.MachineID, key.BotID, routineID)
	if err != nil {
		return err
	}
	type item struct {
		taskID string
		runID  string
	}
	var items []item
	for rows.Next() {
		var tid string
		var raw []byte
		if err = rows.Scan(&tid, &raw); err != nil {
			rows.Close()
			return err
		}
		var task pa.BackgroundTask
		if err = json.Unmarshal(raw, &task); err != nil || task.Routine == nil {
			continue
		}
		items = append(items, item{taskID: tid, runID: task.Routine.RoutineRunID})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, it := range items {
		run, err := readRoutineRunTx(ctx, tx, key, it.runID)
		if err != nil {
			if pa.Code(err) == pa.NotFound {
				_, _ = tx.ExecContext(ctx, `UPDATE project_assistant_background_tasks SET state='cancelled', ended_at=? WHERE machine=? AND bot=? AND task=?`, now, key.MachineID, key.BotID, it.taskID)
				continue
			}
			return err
		}
		if run.Source == "test" {
			continue
		}
		if _, err = tx.ExecContext(ctx, `UPDATE project_assistant_background_tasks SET state='cancelled', ended_at=? WHERE machine=? AND bot=? AND task=?`,
			now, key.MachineID, key.BotID, it.taskID); err != nil {
			return err
		}
		if run.State == pa.TurnQueued {
			run.State = pa.TurnCancelled
			run.NotStartedProved = false
			at := now
			run.FinishedAt = &at
			run.Published = true
			if err = saveRoutineRunTx(ctx, tx, run); err != nil {
				return err
			}
		}
	}
	return nil
}

// pruneRetainedRoutineWorkersTx reclaims oldest terminal routine worker
// aggregates beyond pa.MaxRetainedRoutineWorkers per parent Bot, skipping any
// worker that still has unresolved unknown turns, pending permissions, or an
// owning RoutineRun whose durable state is unknown (preserving its EffectUnknown
// receipt and failure provenance). Parent routine_runs bookkeeping and
// parent-owned output blobs are preserved.
func pruneRetainedRoutineWorkersTx(ctx context.Context, tx *sql.Tx, owner pa.BotKey) error {
	rows, err := tx.QueryContext(ctx, `SELECT task, worker FROM project_assistant_background_tasks
		WHERE machine=? AND bot=? AND state IN ('succeeded','failed','cancelled')
		AND json_extract(CAST(data AS TEXT),'$.routine') IS NOT NULL
		AND NOT EXISTS (
			SELECT 1 FROM project_assistant_routine_runs r
			WHERE r.machine = project_assistant_background_tasks.machine
			AND r.bot = project_assistant_background_tasks.bot
			AND r.id = json_extract(CAST(project_assistant_background_tasks.data AS TEXT),'$.routine.routine_run_id')
			AND r.state = 'unknown'
		)
		ORDER BY order_id DESC LIMIT -1 OFFSET ?`,
		owner.MachineID, owner.BotID, pa.MaxRetainedRoutineWorkers)
	if err != nil {
		return err
	}
	type staleWorker struct {
		taskID   string
		workerID string
	}
	var stale []staleWorker
	for rows.Next() {
		var w staleWorker
		if err = rows.Scan(&w.taskID, &w.workerID); err != nil {
			rows.Close()
			return err
		}
		stale = append(stale, w)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, w := range stale {
		if w.workerID != "" {
			var pendingPerms int
			if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_bot_facts
				WHERE machine=? AND bot=? AND collection='Permissions' AND json_extract(CAST(data AS TEXT),'$.state')='pending'`,
				owner.MachineID, w.workerID).Scan(&pendingPerms); err != nil {
				return err
			}
			if pendingPerms > 0 {
				continue
			}
			if err = deleteBotFacts(ctx, tx, pa.BotKey{MachineID: owner.MachineID, BotID: w.workerID}); err != nil && pa.Code(err) != pa.NotFound {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM project_assistant_background_tasks WHERE machine=? AND bot=? AND task=?`,
			owner.MachineID, owner.BotID, w.taskID); err != nil {
			return err
		}
	}
	return nil
}

func isRoutineWorkerTaskID(taskID string) bool {
	return strings.HasPrefix(taskID, "routine-")
}

// resolveRoutineRunOwnerTx resolves the owning parent aggregate when a routine
// worker updates a RoutineRun inside the worker's own SQLite transaction.
func resolveRoutineRunOwnerTx(ctx context.Context, tx *sql.Tx, a aggregate, r pa.RoutineRun) (aggregate, bool, error) {
	if a.BackgroundOwner != nil {
		parent, err := load(ctx, tx, *a.BackgroundOwner)
		if err != nil {
			return aggregate{}, true, err
		}
		if r.ID == "" || r.Key != parent.Bot.Key || r.Project != parent.Bot.Project || r.ConversationID != parent.Conversation.ID || r.WorkerBotID != a.Bot.Key.BotID || r.TaskID != a.Conversation.ID {
			return aggregate{}, true, failure(pa.ScopeDenied, "routine_run_owner")
		}
		return parent, true, nil
	}
	if r.ID == "" || r.Key != a.Bot.Key || r.Project != a.Bot.Project || r.ConversationID != a.Conversation.ID {
		return aggregate{}, false, failure(pa.ScopeDenied, "routine_run_owner")
	}
	return a, false, nil
}

func validateRoutineRunTurnAndBinding(a aggregate, d pa.Routine, r pa.RoutineRun, isWorkerRun bool) error {
	if r.TurnID != "" {
		if isWorkerRun {
			t, ok := a.Turns[r.TurnID]
			if !ok || t.RoutineRunID != r.ID || t.Fence.Key != a.Bot.Key {
				return failure(pa.ScopeDenied, "routine_turn")
			}
		} else if r.WorkerBotID == "" {
			t, ok := a.Turns[r.TurnID]
			if !ok || t.RoutineRunID != r.ID || t.Fence.Key != r.Key {
				return failure(pa.ScopeDenied, "routine_turn")
			}
		}
	}
	if r.BindingID != "" {
		if isWorkerRun {
			b, ok := a.Bindings[r.BindingID]
			if !ok || b.SessionSlot != "" {
				return failure(pa.ScopeDenied, "routine_slot")
			}
		} else if r.WorkerBotID == "" {
			b, ok := a.Bindings[r.BindingID]
			if !ok || !d.FollowUp && b.SessionSlot != "routine-"+r.ID || d.FollowUp && b.SessionSlot != "" {
				return failure(pa.ScopeDenied, "routine_slot")
			}
		}
	}
	return nil
}

func readRoutineRunOutcomeTx(ctx context.Context, tx *sql.Tx, key pa.BotKey, run pa.RoutineRun, used *int, byteLimit int) (string, *pa.Failure, error) {
	if run.TurnID == "" {
		return "", nil, nil
	}
	targetBot := key.BotID
	if run.WorkerBotID != "" {
		targetBot = run.WorkerBotID
	}
	var text, failed sql.NullString
	err := tx.QueryRowContext(ctx, viewAggregateSQL+`SELECT
 (SELECT json_extract(m.value,'$.text') FROM fact_messages m WHERE json_extract(m.value,'$.turn_id')=? AND json_extract(m.value,'$.kind')='assistant' AND `+viewFenceSQL("m.value", false)+` ORDER BY json_extract(m.value,'$.seq') DESC LIMIT 1),
 (SELECT json_extract(t.value,'$.failure') FROM fact_turns t WHERE t.key=? AND `+viewFenceSQL("t.value", false)+`) FROM a`, key.MachineID, targetBot, run.TurnID, run.TurnID).Scan(&text, &failed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", nil, err
	}
	*used += len(text.String) + len(failed.String)
	if *used > byteLimit {
		return "", nil, failure(pa.CapacityFull, "routine_page_bytes")
	}
	var outFailure *pa.Failure
	if failed.Valid && failed.String != "null" {
		if err = json.Unmarshal([]byte(failed.String), &outFailure); err != nil {
			return "", nil, err
		}
	}
	return text.String, outFailure, nil
}
