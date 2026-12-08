package peerstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
)

const (
	// PeerTerminalRetentionSecondsLimit is how long terminally acknowledged or
	// delivered peer records keep their full payloads before retiring into
	// compact deduplication tombstones: 14 days.
	PeerTerminalRetentionSecondsLimit = 14 * 24 * 60 * 60
	// PeerTombstoneLimit caps retained deduplication tombstones in
	// peer_tombstones with oldest-first rolling eviction once exceeded.
	PeerTombstoneLimit = 16_384
)

var peerTombstoneDDL = []string{
	`CREATE TABLE IF NOT EXISTS peer_tombstones (
		kind TEXT NOT NULL,
		key TEXT NOT NULL,
		request_id TEXT NOT NULL DEFAULT '',
		task_id TEXT NOT NULL DEFAULT '',
		fingerprint TEXT NOT NULL DEFAULT '',
		state TEXT NOT NULL DEFAULT '',
		retired_at INTEGER NOT NULL,
		PRIMARY KEY (kind, key)
	)`,
	`CREATE INDEX IF NOT EXISTS peer_tombstones_request ON peer_tombstones(kind, request_id) WHERE request_id <> ''`,
	`CREATE INDEX IF NOT EXISTS peer_tombstones_retired ON peer_tombstones(retired_at)`,
}

const (
	tombstoneInbox      = "inbox"
	tombstoneOutbox     = "outbox"
	tombstoneTaskStart  = "task_start"
	tombstoneRemoteTask = "remote_task"
	tombstoneTaskEvent  = "task_event"
	tombstoneTaskFinish = "task_finish"
)

// PruneReport summarizes what one peerstore terminal retirement pass freed.
type PruneReport struct {
	InboxRetired       int
	OutboxRetired      int
	TaskStartsRetired  int
	RemoteTasksRetired int
	EventsRetired      int
	TombstonesEvicted  int64
}

func hashParts(parts ...[]byte) string {
	h := sha256.New()
	var sep [1]byte
	for i, p := range parts {
		if i > 0 {
			h.Write(sep[:])
		}
		h.Write(p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func fingerprintInbox(item agenthandoff.InboxItem) string {
	req, _ := json.Marshal(item.Request)
	return hashParts(req, []byte(item.Body))
}

func fingerprintOutbox(item agenthandoff.OutboxItem) string {
	req, _ := json.Marshal(item.Request)
	return hashParts(req)
}

func fingerprintTaskStart(item agenthandoff.TaskStartOutboxItem) string {
	start, _ := json.Marshal(item.Start)
	return hashParts(start, item.Frame)
}

func fingerprintRemoteTask(task agenthandoff.RemoteTask) string {
	start, _ := json.Marshal(task.Start)
	return hashParts(start, []byte(task.Body))
}

func fingerprintTaskEvent(rec agenthandoff.TaskEventRecord) string {
	ev, _ := json.Marshal(rec.Event)
	return hashParts(ev, []byte(rec.Direction), []byte(rec.Body), rec.Frame)
}

type tombstoneMatch int

const (
	tombstoneAbsent tombstoneMatch = iota
	tombstoneIdentical
	tombstoneConflict
)

func checkTombstone(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, kind, key, requestID, fp string) (tombstoneMatch, error) {
	var storedFP string
	err := q.QueryRowContext(ctx,
		`SELECT fingerprint FROM peer_tombstones WHERE kind=? AND key=?`, kind, key).Scan(&storedFP)
	if err == nil {
		if storedFP == fp {
			return tombstoneIdentical, nil
		}
		return tombstoneConflict, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return tombstoneAbsent, err
	}
	if requestID != "" {
		var existingKey string
		err = q.QueryRowContext(ctx,
			`SELECT key FROM peer_tombstones WHERE kind=? AND request_id=?`, kind, requestID).Scan(&existingKey)
		if err == nil {
			return tombstoneConflict, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return tombstoneAbsent, err
		}
	}
	return tombstoneAbsent, nil
}

func hasFinishTombstone(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, taskID, direction string) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx,
		`SELECT 1 FROM peer_tombstones WHERE kind=? AND key=?`,
		tombstoneTaskFinish, taskID+"/"+direction).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// PruneTerminal retires terminally delivered or acknowledged peer records older
// than PeerTerminalRetentionSecondsLimit into compact deduplication tombstones
// and enforces PeerTombstoneLimit by oldest-first rolling eviction.
func (s *Store) PruneTerminal(ctx context.Context, now time.Time) (PruneReport, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PruneReport{}, err
	}
	defer tx.Rollback()
	rep, err := pruneTerminalTx(ctx, tx, now)
	if err != nil {
		return PruneReport{}, err
	}
	return rep, tx.Commit()
}

// TombstoneCount returns the current number of rows in peer_tombstones.
func (s *Store) TombstoneCount(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM peer_tombstones`).Scan(&n)
	return n, err
}

func insertTombstone(ctx context.Context, tx *sql.Tx, kind, key, requestID, taskID, fp, state string, retiredAt int64) error {
	_, err := tx.ExecContext(ctx,
		`INSERT OR REPLACE INTO peer_tombstones(kind,key,request_id,task_id,fingerprint,state,retired_at) VALUES(?,?,?,?,?,?,?)`,
		kind, key, requestID, taskID, fp, state, retiredAt)
	return err
}

func pruneTerminalTx(ctx context.Context, tx *sql.Tx, now time.Time) (PruneReport, error) {
	var rep PruneReport
	cutoff := now.Add(-time.Duration(PeerTerminalRetentionSecondsLimit) * time.Second)
	retiredUnix := now.UTC().Unix()

	if n, err := retireInboxTx(ctx, tx, cutoff, retiredUnix); err != nil {
		return rep, err
	} else {
		rep.InboxRetired = n
	}
	if n, err := retireOutboxTx(ctx, tx, cutoff, retiredUnix); err != nil {
		return rep, err
	} else {
		rep.OutboxRetired = n
	}
	if ts, ev, err := retireSourceTasksTx(ctx, tx, cutoff, retiredUnix); err != nil {
		return rep, err
	} else {
		rep.TaskStartsRetired, rep.EventsRetired = ts, rep.EventsRetired+ev
	}
	if rt, ev, err := retireTargetTasksTx(ctx, tx, cutoff, retiredUnix); err != nil {
		return rep, err
	} else {
		rep.RemoteTasksRetired, rep.EventsRetired = rt, rep.EventsRetired+ev
	}
	res, err := tx.ExecContext(ctx,
		`DELETE FROM peer_tombstones WHERE rowid IN (
			SELECT rowid FROM peer_tombstones ORDER BY retired_at DESC, rowid DESC LIMIT -1 OFFSET ?
		)`, PeerTombstoneLimit)
	if err != nil {
		return rep, err
	}
	if n, err := res.RowsAffected(); err == nil {
		rep.TombstonesEvicted = n
	}
	return rep, nil
}

func retireInboxTx(ctx context.Context, tx *sql.Tx, cutoff time.Time, retiredUnix int64) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, body FROM peer_inbox`)
	if err != nil {
		return 0, err
	}
	type victim struct {
		id   string
		item agenthandoff.InboxItem
	}
	var victims []victim
	for rows.Next() {
		var id string
		var item agenthandoff.InboxItem
		if err := rows.Scan(&id, &pairBody{into: &item}); err != nil {
			rows.Close()
			return 0, err
		}
		if !item.ReadAt.IsZero() && item.ReadAt.Before(cutoff) {
			victims = append(victims, victim{id: id, item: item})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, v := range victims {
		if err := insertTombstone(ctx, tx, tombstoneInbox, v.id, v.item.Request.RequestID, "",
			fingerprintInbox(v.item), "retired", retiredUnix); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM peer_inbox WHERE id=?`, v.id); err != nil {
			return 0, err
		}
	}
	return len(victims), nil
}

func retireOutboxTx(ctx context.Context, tx *sql.Tx, cutoff time.Time, retiredUnix int64) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, body FROM peer_outbox`)
	if err != nil {
		return 0, err
	}
	type victim struct {
		id   string
		item agenthandoff.OutboxItem
	}
	var victims []victim
	for rows.Next() {
		var id string
		var item agenthandoff.OutboxItem
		if err := rows.Scan(&id, &pairBody{into: &item}); err != nil {
			rows.Close()
			return 0, err
		}
		if item.RelayAccepted == "accepted" && item.RelayDelivered == "delivered" &&
			!item.RelayConflict && !item.At.IsZero() && item.At.Before(cutoff) {
			victims = append(victims, victim{id: id, item: item})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, v := range victims {
		if err := insertTombstone(ctx, tx, tombstoneOutbox, v.id, v.item.Request.RequestID, "",
			fingerprintOutbox(v.item), "delivered", retiredUnix); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM peer_outbox WHERE id=?`, v.id); err != nil {
			return 0, err
		}
	}
	return len(victims), nil
}

func retireSourceTasksTx(ctx context.Context, tx *sql.Tx, cutoff time.Time, retiredUnix int64) (int, int, error) {
	// Identify source tasks whose inbound finish event was acknowledged before cutoff.
	rows, err := tx.QueryContext(ctx, `SELECT task_id, body FROM peer_task_events WHERE direction='in' AND kind='finish'`)
	if err != nil {
		return 0, 0, err
	}
	ackedTasks := map[string]bool{}
	for rows.Next() {
		var taskID string
		var rec agenthandoff.TaskEventRecord
		if err := rows.Scan(&taskID, &pairBody{into: &rec}); err != nil {
			rows.Close()
			return 0, 0, err
		}
		if !rec.AcknowledgedAt.IsZero() && rec.AcknowledgedAt.Before(cutoff) {
			ackedTasks[taskID] = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, 0, err
	}
	rows.Close()

	tasksRetired, eventsRetired := 0, 0
	for taskID := range ackedTasks {
		var start agenthandoff.TaskStartOutboxItem
		err := tx.QueryRowContext(ctx, `SELECT body FROM peer_task_starts WHERE id=?`, taskID).Scan(&pairBody{into: &start})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, 0, err
		}
		if err := insertTombstone(ctx, tx, tombstoneTaskStart, taskID, start.Start.RequestID, taskID,
			fingerprintTaskStart(start), "source_acknowledged", retiredUnix); err != nil {
			return 0, 0, err
		}
		var otherSide int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM peer_remote_tasks WHERE id=?`, taskID).Scan(&otherSide); err != nil {
			return 0, 0, err
		}
		evCount := 0
		if otherSide == 0 {
			evCount, err = retireTaskEventsForTaskTx(ctx, tx, taskID, retiredUnix)
			if err != nil {
				return 0, 0, err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM peer_task_starts WHERE id=?`, taskID); err != nil {
			return 0, 0, err
		}
		tasksRetired++
		eventsRetired += evCount
	}
	return tasksRetired, eventsRetired, nil
}

func retireTargetTasksTx(ctx context.Context, tx *sql.Tx, cutoff time.Time, retiredUnix int64) (int, int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT task_id, body FROM peer_task_events WHERE direction='out' AND kind='finish'`)
	if err != nil {
		return 0, 0, err
	}
	deliveredTasks := map[string]bool{}
	for rows.Next() {
		var taskID string
		var rec agenthandoff.TaskEventRecord
		if err := rows.Scan(&taskID, &pairBody{into: &rec}); err != nil {
			rows.Close()
			return 0, 0, err
		}
		if rec.RelayDelivered == "delivered" && !rec.At.IsZero() && rec.At.Before(cutoff) {
			deliveredTasks[taskID] = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, 0, err
	}
	rows.Close()

	tasksRetired, eventsRetired := 0, 0
	for taskID := range deliveredTasks {
		var task agenthandoff.RemoteTask
		err := tx.QueryRowContext(ctx, `SELECT body FROM peer_remote_tasks WHERE id=?`, taskID).Scan(&pairBody{into: &task})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, 0, err
		}
		if task.State != "finished" {
			continue
		}
		if err := insertTombstone(ctx, tx, tombstoneRemoteTask, taskID, task.Start.RequestID, taskID,
			fingerprintRemoteTask(task), "finished", retiredUnix); err != nil {
			return 0, 0, err
		}
		var otherSide int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM peer_task_starts WHERE id=?`, taskID).Scan(&otherSide); err != nil {
			return 0, 0, err
		}
		evCount := 0
		if otherSide == 0 {
			evCount, err = retireTaskEventsForTaskTx(ctx, tx, taskID, retiredUnix)
			if err != nil {
				return 0, 0, err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM peer_remote_tasks WHERE id=?`, taskID); err != nil {
			return 0, 0, err
		}
		tasksRetired++
		eventsRetired += evCount
	}
	return tasksRetired, eventsRetired, nil
}

func retireTaskEventsForTaskTx(ctx context.Context, tx *sql.Tx, taskID string, retiredUnix int64) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, body FROM peer_task_events WHERE task_id=?`, taskID)
	if err != nil {
		return 0, err
	}
	type evRow struct {
		id  string
		rec agenthandoff.TaskEventRecord
	}
	var list []evRow
	for rows.Next() {
		var id string
		var rec agenthandoff.TaskEventRecord
		if err := rows.Scan(&id, &pairBody{into: &rec}); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, evRow{id: id, rec: rec})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, row := range list {
		if err := insertTombstone(ctx, tx, tombstoneTaskEvent, row.id, row.rec.Event.RequestID, taskID,
			fingerprintTaskEvent(row.rec), row.rec.Event.Kind, retiredUnix); err != nil {
			return 0, err
		}
		if row.rec.Event.Kind == agenthandoff.TaskEventFinish {
			if err := insertTombstone(ctx, tx, tombstoneTaskFinish, taskID+"/"+row.rec.Direction, "", taskID,
				row.id, "finish", retiredUnix); err != nil {
				return 0, err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM peer_task_events WHERE task_id=?`, taskID); err != nil {
		return 0, err
	}
	return len(list), nil
}

const (
	inboxCountSQL  = `SELECT (SELECT COUNT(*) FROM peer_inbox) + (SELECT COUNT(*) FROM peer_remote_tasks) + (SELECT COUNT(*) FROM peer_task_events WHERE direction='in')`
	outboxCountSQL = `SELECT (SELECT COUNT(*) FROM peer_outbox) + (SELECT COUNT(*) FROM peer_task_starts) + (SELECT COUNT(*) FROM peer_task_events WHERE direction='out')`
)

// ensureCapacityTx checks countQuery against limit; if full, it retires any
// eligible terminal records into tombstones within the same transaction and
// re-checks once before returning agenthandoff.ErrRecordsFull.
func ensureCapacityTx(ctx context.Context, tx *sql.Tx, countQuery string, limit int) error {
	var count int
	if err := tx.QueryRowContext(ctx, countQuery).Scan(&count); err != nil {
		return err
	}
	if count < limit {
		return nil
	}
	if _, err := pruneTerminalTx(ctx, tx, time.Now().UTC()); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, countQuery).Scan(&count); err != nil {
		return err
	}
	if count >= limit {
		return agenthandoff.ErrRecordsFull
	}
	return nil
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// MarkInboxRead records when the target execution read an inbox item so unread
// messages are never retired by age alone.
func (s *Store) MarkInboxRead(ctx context.Context, id string, at time.Time) error {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	item, err := s.Inbox(ctx, id)
	if err != nil {
		return err
	}
	if !item.ReadAt.IsZero() {
		return nil
	}
	item.ReadAt = at.UTC()
	return s.replace(ctx, "peer_inbox", id, item)
}

func (s *Store) markInboxPageRead(ctx context.Context, items []agenthandoff.InboxItem) {
	now := time.Now().UTC()
	for i := range items {
		if items[i].ReadAt.IsZero() {
			if err := s.MarkInboxRead(ctx, items[i].Request.RequestID, now); err == nil {
				items[i].ReadAt = now
			}
		}
	}
}

func (s *Store) saveOutboxTx(ctx context.Context, item agenthandoff.OutboxItem) error {
	encoded, err := json.Marshal(item)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureCapacityTx(ctx, tx, outboxCountSQL, OutboxLimit); err != nil {
		return err
	}
	if ok, err := checkOutboxTombstone(ctx, tx, item); err != nil || ok {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO peer_outbox(id,body) VALUES(?,?)", item.Request.RequestID, encoded); err != nil {
		return err
	}
	return tx.Commit()
}

func checkInboxTombstone(ctx context.Context, q rowQuerier, item agenthandoff.InboxItem) (bool, error) {
	m, err := checkTombstone(ctx, q, tombstoneInbox, item.Request.RequestID, item.Request.RequestID, fingerprintInbox(item))
	if err != nil {
		return false, err
	}
	if m == tombstoneConflict {
		return false, errors.New("peer_inbox_request_conflict")
	}
	return m == tombstoneIdentical, nil
}

func checkOutboxTombstone(ctx context.Context, q rowQuerier, item agenthandoff.OutboxItem) (bool, error) {
	m, err := checkTombstone(ctx, q, tombstoneOutbox, item.Request.RequestID, item.Request.RequestID, fingerprintOutbox(item))
	if err != nil {
		return false, err
	}
	if m == tombstoneConflict {
		return false, errors.New("peer_outbox_request_conflict")
	}
	return m == tombstoneIdentical, nil
}

func checkTaskStartTombstone(ctx context.Context, q rowQuerier, item agenthandoff.TaskStartOutboxItem) (bool, error) {
	m, err := checkTombstone(ctx, q, tombstoneTaskStart, item.Start.TaskID, item.Start.RequestID, fingerprintTaskStart(item))
	if err != nil {
		return false, err
	}
	if m == tombstoneConflict {
		return false, errors.New("peer_task_start_outbox_conflict")
	}
	return m == tombstoneIdentical, nil
}

func checkRemoteTaskTombstone(ctx context.Context, q rowQuerier, task agenthandoff.RemoteTask) (bool, error) {
	m, err := checkTombstone(ctx, q, tombstoneRemoteTask, task.Start.TaskID, task.Start.RequestID, fingerprintRemoteTask(task))
	if err != nil {
		return false, err
	}
	if m == tombstoneConflict {
		return false, errors.New("peer_remote_task_conflict")
	}
	return m == tombstoneIdentical, nil
}

func checkTaskEventTombstone(ctx context.Context, q rowQuerier, rec agenthandoff.TaskEventRecord) (bool, error) {
	key := taskEventKey(rec.Event)
	m, err := checkTombstone(ctx, q, tombstoneTaskEvent, key, rec.Event.RequestID, fingerprintTaskEvent(rec))
	if err != nil {
		return false, err
	}
	if m == tombstoneConflict {
		return false, errors.New("peer_task_event_conflict")
	}
	if m == tombstoneIdentical {
		return true, nil
	}
	if rec.Event.Kind == agenthandoff.TaskEventFinish {
		dup, err := hasFinishTombstone(ctx, q, rec.Event.Start.TaskID, rec.Direction)
		if err != nil {
			return false, err
		}
		if dup {
			return false, errors.New("peer_task_finish_duplicate")
		}
	}
	// Reject late non-finish events targeting an already-retired task so they
	// cannot create permanent orphan rows in peer_task_events.
	var retired int
	err = q.QueryRowContext(ctx,
		`SELECT 1 FROM peer_tombstones WHERE kind IN (?,?) AND key=? LIMIT 1`,
		tombstoneTaskStart, tombstoneRemoteTask, rec.Event.Start.TaskID).Scan(&retired)
	if err == nil {
		return false, errors.New("peer_task_retired")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	return false, nil
}
