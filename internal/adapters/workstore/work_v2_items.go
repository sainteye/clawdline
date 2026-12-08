package workstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	domainledger "github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

const workV2Columns = `id, project_id, project_path, kind, title, description,
  acceptance_criteria, acceptance_version, acceptance_digest, phase, condition, user_action,
  deployment_policy, owner_session, created_by, created_at, updated_at, closed_at, cycle,
  gate_snapshot_cycle, gate_snapshot_at, planning_gate, verify_gate, cycle_base_commit, version, created_via, parent_id,
  review_required, decision_id`

const workV2ItemColumns = `i.id, i.project_id, i.project_path, i.kind, i.title, i.description,
  i.acceptance_criteria, i.acceptance_version, i.acceptance_digest, i.phase, i.condition, i.user_action,
  i.deployment_policy, i.owner_session, i.created_by, i.created_at, i.updated_at, i.closed_at, i.cycle,
  i.gate_snapshot_cycle, i.gate_snapshot_at, i.planning_gate, i.verify_gate, i.cycle_base_commit, i.version, i.created_via, i.parent_id,
  i.review_required, i.decision_id`

func scanWorkV2(sc scanner) (work.ItemV2, error) {
	var i work.ItemV2
	var created, updated, gateAt int64
	var closed sql.NullInt64
	var via string
	err := sc.Scan(&i.ID, &i.ProjectID, &i.ProjectPath, &i.Kind, &i.Title, &i.Description,
		&i.AcceptanceCriteria, &i.AcceptanceVersion, &i.AcceptanceDigest, &i.Phase,
		&i.Condition, &i.UserAction, &i.DeploymentPolicy, &i.OwnerSession, &i.CreatedBy, &created, &updated, &closed,
		&i.Cycle, &i.GateSnapshotCycle, &gateAt, &i.PlanningGate, &i.VerifyGate, &i.CycleBaseCommit,
		&i.Version, &via, &i.ParentID, &i.ReviewRequired, &i.DecisionID)
	if err == sql.ErrNoRows {
		return work.ItemV2{}, domainledger.ErrNoWorkV2
	}
	if err != nil {
		return work.ItemV2{}, err
	}
	i.CreatedAt, i.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	if gateAt > 0 {
		i.GateSnapshotAt = time.Unix(gateAt, 0)
	}
	if closed.Valid {
		i.ClosedAt = time.Unix(closed.Int64, 0)
	}
	if via != "" {
		var v work.CreatedViaV2
		// A column this daemon wrote and cannot read is kept out of the
		// answer rather than failing the whole Board read.
		if json.Unmarshal([]byte(via), &v) == nil && (v.Run != "" || v.Epic != "") {
			i.CreatedVia = &v
		}
	}
	return i, nil
}

func createdViaColumn(v *work.CreatedViaV2) string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func gateSnapshotUnix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func (t *ItemTx) Item(id string) (work.ItemV2, error) {
	return scanWorkV2(t.tx.QueryRowContext(t.ctx, `SELECT `+workV2Columns+` FROM work_v2_items WHERE id = ?`, id))
}

// AcceptanceChangedAt reads the event that established the current contract,
// rather than the item's later phase or condition update time.
func (t *ItemTx) AcceptanceChangedAt(i work.ItemV2) (time.Time, error) {
	var at int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT at FROM work_v2_events WHERE work_id=?
	  AND kind='item.edited' AND json_valid(payload)
	  AND json_extract(payload, '$.acceptance')=1
	  AND json_extract(payload, '$.acceptance_version')=?
	  ORDER BY seq DESC LIMIT 1`, i.ID, i.AcceptanceVersion).Scan(&at)
	if err == sql.ErrNoRows && i.AcceptanceVersion == 1 {
		err = t.tx.QueryRowContext(t.ctx, `SELECT at FROM work_v2_events WHERE work_id=?
		  AND kind='item.created' ORDER BY seq LIMIT 1`, i.ID).Scan(&at)
	}
	return time.Unix(at, 0), err
}

func (t *ItemTx) ActiveOwnedItemCount(session string) (int64, error) {
	return t.count(`owner_session=? AND phase NOT IN ('done','cancelled')`, session)
}

// Tasks is every broker task bound to a Board item: the ones whose work_id
// is the item, and the ones that carry it among their also_work_ids (one
// child doing several items). The second half reads only the rows that carry
// any (the partial index broker_tasks_also_work), not the whole table.
func (t *ItemTx) Tasks(id string) ([]BrokerRow, error) {
	return queryWorkV2Tasks(t.ctx, t.tx, id)
}

func queryWorkV2Tasks(ctx context.Context, q querier, id string) ([]BrokerRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+ledger.BrokerColumns+` FROM broker_tasks
	  WHERE json_valid(record) AND json_extract(record, '$.work_id') = ?
	  UNION
	  SELECT `+ledger.BrokerColumns+` FROM broker_tasks
	  WHERE json_valid(record) AND json_extract(record, '$.also_work_ids') IS NOT NULL
	    AND EXISTS (SELECT 1 FROM json_each(record, '$.also_work_ids') WHERE value = ?)
	  ORDER BY created_at,id`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BrokerRow{}
	for rows.Next() {
		r, err := ledger.ScanBroker(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *ItemStore) WorkV2Item(ctx context.Context, id string) (work.ItemV2, error) {
	if err := reading(); err != nil {
		return work.ItemV2{}, err
	}
	return scanWorkV2(s.base.Reader().QueryRowContext(ctx, `SELECT `+workV2Columns+` FROM work_v2_items WHERE id = ?`, id))
}

func (t *ItemTx) count(where string, args ...any) (int64, error) {
	var n int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM work_v2_items WHERE `+where, args...).Scan(&n)
	return n, err
}

func (t *ItemTx) CreateItem(i work.ItemV2, actor, payload string) error {
	if i.AcceptanceVersion == 0 || i.AcceptanceDigest == "" {
		work.SetAcceptance(&i, i.AcceptanceCriteria)
	}
	where := `phase NOT IN ('done','cancelled') AND kind IN ('feature','issue','epic','refactor')`
	limit, full := int64(t.s.policy.OpenItems), domainledger.ErrWorkV2Full
	if i.Planning() {
		where, limit, full = `kind = 'plan' AND phase NOT IN ('done','cancelled')`, t.s.policy.PlanningItems, domainledger.ErrPlanningV2Full
	}
	if n, err := t.count(where); err != nil {
		return err
	} else if n >= limit {
		return full
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_items
	      (id, project_id, project_path, kind, title, description, acceptance_criteria, acceptance_version,
	       acceptance_digest, phase, condition, user_action, deployment_policy, owner_session, created_by,
	       created_at, updated_at, closed_at, cycle, gate_snapshot_cycle, gate_snapshot_at, planning_gate, verify_gate,
	       cycle_base_commit, version, created_via, parent_id, review_required, decision_id)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		i.ID, i.ProjectID, i.ProjectPath, i.Kind, i.Title, i.Description, i.AcceptanceCriteria,
		i.AcceptanceVersion, i.AcceptanceDigest, i.Phase, i.Condition,
		i.UserAction, i.DeploymentPolicy, i.OwnerSession, i.CreatedBy, i.CreatedAt.Unix(), i.UpdatedAt.Unix(), i.Cycle,
		i.GateSnapshotCycle, gateSnapshotUnix(i.GateSnapshotAt), i.PlanningGate, i.VerifyGate, i.CycleBaseCommit, i.Version,
		createdViaColumn(i.CreatedVia), i.ParentID, i.ReviewRequired, i.DecisionID)
	if err != nil {
		return err
	}
	t.wrote++
	return t.AppendEvent(work.EventV2{WorkID: i.ID, Kind: "item.created", Actor: actor,
		PreviousVersion: 0, NextVersion: i.Version, Payload: payload, At: i.CreatedAt})
}

// Children counts an Epic's child items: all of them, open or closed, and
// the open ones among them.
func (t *ItemTx) Children(parentID string) (all, open int64, err error) {
	err = t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN phase NOT IN ('done','cancelled') THEN 1 ELSE 0 END),0)
    FROM work_v2_items WHERE parent_id = ?`, parentID).Scan(&all, &open)
	return all, open, err
}

// ItemsCreatedBy counts every item, open or closed, whose creator is actor —
// how many items one person's message has already backed.
func (t *ItemTx) ItemsCreatedBy(actor string) (int64, error) {
	return t.count(`created_by = ?`, actor)
}

// PristineEquivalentItem finds the item an uncertain create already wrote.
// A second, independently keyed press must not turn the same user decision
// into two unassigned cards. Only an untouched item is reusable: once either
// a person or a Session changes it, an identical create is a new decision.
func (t *ItemTx) PristineEquivalentItem(i work.ItemV2) (work.ItemV2, bool, error) {
	found, err := scanWorkV2(t.tx.QueryRowContext(t.ctx, `SELECT `+workV2Columns+` FROM work_v2_items
      WHERE project_id=? AND project_path=? AND kind=? AND title=? AND description=? AND acceptance_criteria=?
        AND deployment_policy=? AND review_required=? AND phase='created' AND owner_session='' AND closed_at IS NULL
        AND created_via='' AND cycle=1 AND version=1
      ORDER BY created_at, id LIMIT 1`,
		i.ProjectID, i.ProjectPath, i.Kind, i.Title, i.Description, i.AcceptanceCriteria, i.DeploymentPolicy, i.ReviewRequired))
	if errors.Is(err, domainledger.ErrNoWorkV2) {
		return work.ItemV2{}, false, nil
	}
	return found, err == nil, err
}

// PutItem writes one item change and its event. Every change passes through
// here, so here is where an item that stops waiting on a decision — its
// condition cleared or replaced, another decision linked, its owner changed,
// the item closed — withdraws that decision in the same transaction
// (work.LeaveDecision): a Session that no longer waits must not leave the
// person a question in "Waiting on you".
func (t *ItemTx) PutItem(prev, next work.ItemV2, kind, actor, payload string) error {
	return t.putItem(prev, next, kind, actor, payload, true)
}

// HandOverItem is PutItem for a handoff's owner change. When the item waits
// on the person (work.HandedOverWaiting), its decision goes with it: the link
// stays, and the open decision is re-addressed to the new owner in the same
// transaction instead of being withdrawn. Any other change is PutItem's.
func (t *ItemTx) HandOverItem(prev, next work.ItemV2, kind, actor, payload string) error {
	if !work.HandedOverWaiting(prev, next) {
		return t.PutItem(prev, next, kind, actor, payload)
	}
	if err := t.putItem(prev, next, kind, actor, payload, false); err != nil {
		return err
	}
	res, err := t.tx.ExecContext(t.ctx, `UPDATE decisions SET session = ?, version = version + 1
	  WHERE id = ? AND session = ? AND state = 'open'`, next.OwnerSession, prev.DecisionID, prev.OwnerSession)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	t.wrote++
	body, _ := json.Marshal(map[string]any{"decision_id": prev.DecisionID, "from_session": prev.OwnerSession,
		"to_session": next.OwnerSession})
	return t.AppendEvent(work.EventV2{WorkID: prev.ID, Kind: "decision.handed_off", Actor: actor,
		PreviousVersion: prev.Version + 1, NextVersion: prev.Version + 1, Payload: string(body), At: next.UpdatedAt})
}

func (t *ItemTx) putItem(prev, next work.ItemV2, kind, actor, payload string, leave bool) error {
	left := ""
	if leave {
		left = work.LeaveDecision(prev, &next)
	}
	res, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_items SET project_id=?, project_path=?, kind=?, title=?,
	      description=?, acceptance_criteria=?, acceptance_version=?, acceptance_digest=?, phase=?, condition=?, user_action=?,
	      decision_id=?, deployment_policy=?, owner_session=?, updated_at=?, closed_at=?, cycle=?, gate_snapshot_cycle=?, gate_snapshot_at=?, planning_gate=?,
	      verify_gate=?, cycle_base_commit=?, review_required=?, version=version+1 WHERE id=? AND version=?`,
		next.ProjectID, next.ProjectPath, next.Kind, next.Title, next.Description, next.AcceptanceCriteria,
		next.AcceptanceVersion, next.AcceptanceDigest, next.Phase, next.Condition,
		next.UserAction, next.DecisionID, next.DeploymentPolicy, next.OwnerSession, next.UpdatedAt.Unix(), ledger.ZeroOrUnix(next.ClosedAt), next.Cycle,
		next.GateSnapshotCycle, gateSnapshotUnix(next.GateSnapshotAt), next.PlanningGate, next.VerifyGate,
		next.CycleBaseCommit, next.ReviewRequired, prev.ID, prev.Version)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrConflict
	}
	t.wrote++
	next.Version = prev.Version + 1
	t.changes = append(t.changes, domainledger.WorkV2Change{Prev: prev, Next: next})
	if prev.Phase != next.Phase {
		if err := t.enterPhase(prev.ID, next.Phase, next.UpdatedAt); err != nil {
			return err
		}
	}
	if err := t.AppendEvent(work.EventV2{WorkID: prev.ID, Kind: kind, Actor: actor,
		PreviousVersion: prev.Version, NextVersion: next.Version, Payload: payload, At: next.UpdatedAt}); err != nil {
		return err
	}
	if left == "" {
		return nil
	}
	return t.withdrawDecision(left, next, actor)
}

// withdrawDecision withdraws the decision an item stopped waiting on, if it
// is still open, and records that on the item. A decision already answered,
// defaulted or withdrawn — the usual case when its own end cleared the item —
// is left as it is.
func (t *ItemTx) withdrawDecision(id string, item work.ItemV2, actor string) error {
	p := t.participation()
	prev, err := p.Decision(id)
	if errors.Is(err, domainledger.ErrNoDecision) {
		return nil
	}
	if err != nil {
		return err
	}
	next, ok := work.WithdrawDecision(prev, actor, item.UpdatedAt)
	if !ok {
		return nil
	}
	if err := p.PutDecision(next, &prev, 0); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"decision_id": id, "state": next.State})
	return t.AppendEvent(work.EventV2{WorkID: item.ID, Kind: "decision.withdrawn", Actor: actor,
		PreviousVersion: item.Version, NextVersion: item.Version, Payload: string(body), At: item.UpdatedAt})
}

// participation is the decisions register as this transaction sees it: the
// same SQL transaction, so a decision and the item that waits on it change
// together or not at all.
func (t *ItemTx) participation() *WorkTx {
	return &WorkTx{t.workV2State}
}

// Decision reads one decision inside this item transaction.
func (t *ItemTx) Decision(id string) (work.Decision, error) {
	return t.participation().Decision(id)
}

// enterPhase counts one more entry into a phase. Every phase change passes
// through PutItem, so the occurrence is the item's own count of phase entries:
// a person who saw an item in deploying has not seen it after it went back to
// implementing and came to deploying again. An item that has not changed
// phase since this table existed has no row, and reads as nothing to accept:
// a store upgraded under a long Board must not raise every finished item at once.
func (t *ItemTx) enterPhase(workID string, phase work.Phase, at time.Time) error {
	if _, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_phase_receipts (work_id, phase, occurrence, entered_at)
	      VALUES (?, ?, 1, ?)
	      ON CONFLICT(work_id) DO UPDATE SET phase=excluded.phase, occurrence=occurrence+1, entered_at=excluded.entered_at`,
		workID, phase, at.Unix()); err != nil {
		return err
	}
	t.wrote++
	return nil
}

// MarkWorkV2PhaseSeen records that the person opened an item while it showed
// phase. Only the occurrence the item is in now is marked, and only when it is
// still that phase: a view of deploying that answers after the item moved on
// says nothing about the phase it moved to. It answers whether the receipt
// was new; an already-seen, moved-on or never-entered occurrence is not an
// error, because opening an item is not a request that can fail.
func (s *ItemStore) MarkWorkV2PhaseSeen(ctx context.Context, workID string, phase work.Phase, at time.Time) (bool, error) {
	marked := false
	err := s.WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		res, err := tx.tx.ExecContext(ctx, `UPDATE work_v2_phase_receipts SET seen_occurrence=occurrence, seen_at=?
		  WHERE work_id=? AND phase=? AND seen_occurrence<occurrence
		    AND EXISTS (SELECT 1 FROM work_v2_items i WHERE i.id=work_v2_phase_receipts.work_id AND i.phase=?)`,
			at.Unix(), workID, phase, phase)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		tx.wrote += n
		marked = n > 0
		return nil
	})
	return marked, err
}

// PendingAcceptance is the newest Board item a Session delivered that the
// person has not opened since it reached deploying or done, and how many such
// items that Session has.
type PendingAcceptance struct {
	WorkID    string
	Title     string
	Phase     work.Phase
	EnteredAt time.Time
	Count     int64
}

// WorkV2PendingAcceptanceForSessions answers, for each conversation, the
// item waiting for the person to look at it. A deploying item belongs to its
// owner_session; a done item has released its owner, so it belongs to the
// Session whose assignment was released when it closed, as in
// CompletedWorkV2ForSession. A conversation with nothing pending is absent
// from the answer; an error means none of them can be told apart from it.
// The answer is one row per conversation whatever the Board holds.
func (s *ItemStore) WorkV2PendingAcceptanceForSessions(ctx context.Context, sessionIDs []string) (map[string]PendingAcceptance, error) {
	if err := reading(); err != nil {
		return nil, err
	}
	out := map[string]PendingAcceptance{}
	ids := make([]string, 0, len(sessionIDs))
	for _, id := range sessionIDs {
		if strings.TrimSpace(id) != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	// SQLite takes the bare columns of an aggregate query from the row that
	// gave MAX: the newest entry is the one named, the count covers the rest.
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT owner, id, title, phase, MAX(entered_at), COUNT(*) FROM (
		  SELECT i.owner_session AS owner, i.id, i.title, i.phase, r.entered_at
		  FROM work_v2_items i JOIN work_v2_phase_receipts r ON r.work_id=i.id AND r.phase=i.phase
		  WHERE i.phase='deploying' AND r.seen_occurrence<r.occurrence
		    AND i.owner_session IN (SELECT value FROM json_each(?1))
		  UNION ALL
		  SELECT a.session_id AS owner, i.id, i.title, i.phase, r.entered_at
		  FROM work_v2_items i JOIN work_v2_phase_receipts r ON r.work_id=i.id AND r.phase=i.phase
		  JOIN work_v2_assignments a ON a.work_id=i.id AND a.state='released' AND a.released_at=i.closed_at
		  WHERE i.phase='done' AND r.seen_occurrence<r.occurrence
		    AND a.session_id IN (SELECT value FROM json_each(?1))
		) GROUP BY owner`, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var owner string
		var p PendingAcceptance
		var entered int64
		if err := rows.Scan(&owner, &p.WorkID, &p.Title, &p.Phase, &entered, &p.Count); err != nil {
			return nil, err
		}
		p.EnteredAt = time.Unix(entered, 0)
		out[owner] = p
	}
	return out, rows.Err()
}

// LatestEventOf returns the kind and actor of the newest event of one of the
// given kinds for one item, or empty strings when there is none. seq is the
// event ledger's insertion order.
func (t *ItemTx) LatestEventOf(workID string, kinds ...string) (kind, actor string, err error) {
	if len(kinds) == 0 {
		return "", "", nil
	}
	args := []any{workID}
	for _, k := range kinds {
		args = append(args, k)
	}
	err = t.tx.QueryRowContext(t.ctx, `SELECT kind, actor FROM work_v2_events WHERE work_id=? AND kind IN (?`+
		strings.Repeat(",?", len(kinds)-1)+`) ORDER BY seq DESC LIMIT 1`, args...).Scan(&kind, &actor)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return kind, actor, err
}

func (t *ItemTx) AppendEvent(e work.EventV2) error {
	if strings.TrimSpace(e.Payload) == "" {
		e.Payload = "{}"
	}
	if _, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_events
      (work_id, kind, actor, previous_version, next_version, payload, at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		e.WorkID, e.Kind, e.Actor, e.PreviousVersion, e.NextVersion, e.Payload, e.At.Unix()); err != nil {
		return err
	}
	t.wrote++
	return nil
}

func queryWorkV2(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, stmt string, args ...any) ([]work.ItemV2, error) {
	rows, err := q.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.ItemV2{}
	for rows.Next() {
		i, err := scanWorkV2(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *ItemStore) WorkV2Items(ctx context.Context, project, owner, status, search string, limit int) ([]work.ItemV2, bool, error) {
	return s.WorkV2ItemsPage(ctx, project, owner, status, search, 0, "", limit)
}

// WorkV2ItemsPage reads one newest-first keyset page. The last row from the
// preceding page is named by afterUpdated and afterID; an empty id is the first
// page. Rows that change after a page was read move to the front on the next
// fresh read instead of making an offset skip or duplicate unrelated rows.
func (s *ItemStore) WorkV2ItemsPage(ctx context.Context, project, owner, status, search string,
	afterUpdated int64, afterID string, limit int) ([]work.ItemV2, bool, error) {
	if err := reading(); err != nil {
		return nil, false, err
	}
	if limit <= 0 {
		return nil, false, fmt.Errorf("work v2 limit is required")
	}
	stmt := `SELECT ` + workV2Columns + ` FROM work_v2_items WHERE 1=1`
	args := []any{}
	if project != "" {
		stmt += ` AND project_id = ?`
		args = append(args, project)
	}
	if owner != "" {
		stmt += ` AND owner_session = ?`
		args = append(args, owner)
	}
	switch status {
	case "open":
		stmt += ` AND phase NOT IN ('done','cancelled')`
	case "done":
		stmt += ` AND phase = 'done'`
	case "all":
	default:
		return nil, false, fmt.Errorf("unknown work v2 status %q", status)
	}
	if search = strings.TrimSpace(search); search != "" {
		stmt += ` AND (instr(lower(title), lower(?)) > 0 OR instr(lower(description), lower(?)) > 0)`
		args = append(args, search, search)
	}
	if afterID != "" {
		stmt += ` AND (updated_at < ? OR (updated_at = ? AND id < ?))`
		args = append(args, afterUpdated, afterUpdated, afterID)
	}
	stmt += ` ORDER BY updated_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)
	items, err := queryWorkV2(ctx, s.base.Reader(), stmt, args...)
	if len(items) > limit {
		return items[:limit], true, err
	}
	return items, false, err
}

// CompletedWorkV2ForSession keeps a Session's own completed responsibility
// visible after completion releases owner_session. The assignment released in
// the same transaction as closed_at identifies the completing Session; an
// older assignee must not be offered somebody else's completion to retract.
func (s *ItemStore) CompletedWorkV2ForSession(ctx context.Context, session string, limit int) ([]work.ItemV2, bool, error) {
	if err := reading(); err != nil {
		return nil, false, err
	}
	if session == "" || limit <= 0 {
		return nil, false, fmt.Errorf("session and work v2 limit are required")
	}
	rows, err := queryWorkV2(ctx, s.base.Reader(), `SELECT `+workV2ItemColumns+` FROM work_v2_items i
    WHERE i.phase='done' AND EXISTS (
      SELECT 1 FROM work_v2_assignments a
      WHERE a.work_id=i.id AND a.session_id=? AND a.state='released' AND a.released_at=i.closed_at
    ) ORDER BY i.closed_at DESC, i.id DESC LIMIT ?`, session, limit+1)
	if len(rows) > limit {
		return rows[:limit], true, err
	}
	return rows, false, err
}

// WorkV2Tasks is WorkV2Tx.Tasks outside a write: the broker tasks bound to
// one item, for a read.
func (s *ItemStore) WorkV2Tasks(ctx context.Context, workID string) ([]BrokerRow, error) {
	if err := reading(); err != nil {
		return nil, err
	}
	return queryWorkV2Tasks(ctx, s.base.Reader(), workID)
}
