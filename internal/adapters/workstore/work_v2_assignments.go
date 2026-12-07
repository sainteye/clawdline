package workstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func scanAssignmentV2(sc scanner) (work.AssignmentV2, error) {
	var a work.AssignmentV2
	var created, updated int64
	var released sql.NullInt64
	var via string
	err := sc.Scan(&a.ID, &a.WorkID, &a.Mode, &a.SessionID, &a.TerminalID, &a.Assistant, &a.Model,
		&a.State, &a.HumanActor, &a.RootAssignment, &a.Failure, &created, &updated, &released, &via, &a.Persona,
		&a.GatePreviewed, &a.PlanningGate, &a.VerifyGate, &a.CycleBaseCommit)
	if err != nil {
		return a, err
	}
	a.CreatedAt, a.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	if released.Valid {
		a.ReleasedAt = time.Unix(released.Int64, 0)
	}
	if via != "" {
		var v work.CreatedViaV2
		// Kept out of the answer, as an item's created_via is, when unreadable.
		if json.Unmarshal([]byte(via), &v) == nil && v.Run != "" {
			a.ClaimedVia = &v
		}
	}
	return a, nil
}

const assignmentV2Columns = `id, work_id, mode, session_id, terminal_id, assistant, model, state,
  human_actor, root_assignment_id, failure, created_at, updated_at, released_at, claimed_via, persona,
  gate_previewed, planning_gate, verify_gate, cycle_base_commit`

// AssignmentsClaimedBy counts every assignment, active or released, a Session
// claimed on actor's word — how many items one person's message has already
// had claimed.
func (t *AssignmentTx) AssignmentsClaimedBy(actor string) (int64, error) {
	var n int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM work_v2_assignments
    WHERE human_actor = ? AND claimed_via <> ''`, actor).Scan(&n)
	return n, err
}

func (t *AssignmentTx) ActiveAssignment(workID string) (work.AssignmentV2, error) {
	a, err := scanAssignmentV2(t.tx.QueryRowContext(t.ctx, `SELECT `+assignmentV2Columns+`
    FROM work_v2_assignments WHERE work_id=? AND state='active'`, workID))
	if err == sql.ErrNoRows {
		return work.AssignmentV2{}, nil
	}
	return a, err
}

// PendingAssignment is any new-Session assignment still in flight, including
// the interval before its Root Assignment has an id or opens a dialog.
func (t *AssignmentTx) PendingAssignment(workID string) (work.AssignmentV2, error) {
	a, err := scanAssignmentV2(t.tx.QueryRowContext(t.ctx, `SELECT `+assignmentV2Columns+`
    FROM work_v2_assignments WHERE work_id=? AND state='assigning'
    ORDER BY rowid DESC LIMIT 1`, workID))
	if err == sql.ErrNoRows {
		return work.AssignmentV2{}, nil
	}
	return a, err
}

// AwaitedAssignment is the item's pending assignment whose Feature Root is
// waiting on a dialog (WorkV2AwaitedAssignments); zero when there is none.
func (t *AssignmentTx) AwaitedAssignment(workID string) (work.AssignmentV2, error) {
	a, err := scanAssignmentV2(t.tx.QueryRowContext(t.ctx, `SELECT `+assignmentV2Columns+`
    FROM work_v2_assignments WHERE work_id=? AND state='assigning' AND root_assignment_id<>''
    ORDER BY rowid DESC LIMIT 1`, workID))
	if err == sql.ErrNoRows {
		return work.AssignmentV2{}, nil
	}
	return a, err
}

// LatestAssignment returns the last assignment fact written for one item.
// rowid is the insertion order inside this append-only ledger; timestamps have
// one-second precision and cannot distinguish two assignments made together.
func (t *AssignmentTx) LatestAssignment(workID string) (work.AssignmentV2, error) {
	a, err := scanAssignmentV2(t.tx.QueryRowContext(t.ctx, `SELECT `+assignmentV2Columns+`
    FROM work_v2_assignments WHERE work_id=? ORDER BY rowid DESC LIMIT 1`, workID))
	if err == sql.ErrNoRows {
		return work.AssignmentV2{}, nil
	}
	return a, err
}

func (t *AssignmentTx) Assignment(id string) (work.AssignmentV2, error) {
	a, err := scanAssignmentV2(t.tx.QueryRowContext(t.ctx, `SELECT `+assignmentV2Columns+`
    FROM work_v2_assignments WHERE id=?`, id))
	if err == sql.ErrNoRows {
		return work.AssignmentV2{}, errors.New("no such v2 assignment")
	}
	return a, err
}

func (t *AssignmentTx) CreateAssignment(a work.AssignmentV2) error {
	if a.State == "assigning" {
		var n int64
		if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM work_v2_assignments WHERE state='assigning'`).Scan(&n); err != nil {
			return err
		} else if n >= t.s.policy.Assignments {
			return errors.New("work v2 assignments full")
		}
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_assignments
      (id, work_id, mode, session_id, terminal_id, assistant, model, state, human_actor,
       root_assignment_id, failure, created_at, updated_at, released_at, claimed_via, persona,
	       gate_previewed, planning_gate, verify_gate, cycle_base_commit)
	      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.WorkID, a.Mode, a.SessionID, a.TerminalID, a.Assistant, a.Model, a.State, a.HumanActor,
		a.RootAssignment, a.Failure, a.CreatedAt.Unix(), a.UpdatedAt.Unix(), ledger.ZeroOrUnix(a.ReleasedAt),
		createdViaColumn(a.ClaimedVia), a.Persona, a.GatePreviewed, a.PlanningGate, a.VerifyGate, a.CycleBaseCommit)
	if err == nil {
		t.wrote++
	}
	return err
}

func (t *AssignmentTx) UpdateAssignment(a work.AssignmentV2) error {
	res, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_assignments SET session_id=?, terminal_id=?, assistant=?,
      model=?, state=?, root_assignment_id=?, failure=?, updated_at=?, released_at=?, gate_previewed=?,
	      planning_gate=?, verify_gate=?, cycle_base_commit=? WHERE id=?`,
		a.SessionID, a.TerminalID, a.Assistant, a.Model, a.State, a.RootAssignment, a.Failure,
		a.UpdatedAt.Unix(), ledger.ZeroOrUnix(a.ReleasedAt), a.GatePreviewed, a.PlanningGate, a.VerifyGate,
		a.CycleBaseCommit, a.ID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errors.New("no such v2 assignment")
	}
	t.wrote++
	return nil
}

// WorkV2Assignment reads one durable assignment by id. Activation uses it to
// retain the gate preview that was shown to a Root Assignment before a dialog
// or daemon restart.
func (s *AssignmentStore) WorkV2Assignment(ctx context.Context, id string) (work.AssignmentV2, error) {
	if err := reading(); err != nil {
		return work.AssignmentV2{}, err
	}
	return scanAssignmentV2(s.base.Reader().QueryRowContext(ctx, `SELECT `+assignmentV2Columns+`
    FROM work_v2_assignments WHERE id=?`, id))
}

func (s *AssignmentStore) WorkV2Assignments(ctx context.Context, workID string) ([]work.AssignmentV2, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT `+assignmentV2Columns+`
    FROM work_v2_assignments WHERE work_id=? ORDER BY created_at, id`, workID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.AssignmentV2{}
	for rows.Next() {
		a, err := scanAssignmentV2(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// WorkV2AwaitedAssignments is every new-Session assignment still pending on a
// Feature Root that was opened and is waiting for a person to answer its first
// screen. Pending rows are bounded by the registered capacity.
func (s *AssignmentStore) WorkV2AwaitedAssignments(ctx context.Context) ([]work.AssignmentV2, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT `+assignmentV2Columns+`
    FROM work_v2_assignments WHERE state='assigning' AND root_assignment_id<>'' ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.AssignmentV2{}
	for rows.Next() {
		a, err := scanAssignmentV2(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// WorkV2ActiveClaim is the person's message a Session claimed an item on,
// when the item's active assignment is such a claim; nil otherwise.
func (s *AssignmentStore) WorkV2ActiveClaim(ctx context.Context, workID string) (*work.CreatedViaV2, error) {
	a, err := scanAssignmentV2(s.base.Reader().QueryRowContext(ctx, `SELECT `+assignmentV2Columns+`
    FROM work_v2_assignments WHERE work_id=? AND state='active' AND claimed_via <> ''`, workID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return a.ClaimedVia, err
}

// WorkV2Relations reads the bounded relation sets shown on a page of
// Board cards. Each table is read once for the whole page; callers do not
// multiply store round trips by the number of cards.
type WorkV2Relations struct {
	Documents  map[string][]work.DocumentV2
	Images     map[string][]work.ImageV2
	Steps      map[string][]work.StepV2
	StepCounts map[string]WorkV2StepCounts
	Claims     map[string]*work.CreatedViaV2
	Progress   map[string]WorkV2CardProgress
}

// WorkV2StepCounts summarizes an item's to-do steps for Board cards without
// loading every step row into list responses.
type WorkV2StepCounts struct {
	Total     int
	Done      int
	Open      int
	Cancelled int
}

// WorkV2CardProgress is the latest phase transition's card-sized evidence.
// It is read from append-only events rather than the item's edit timestamp.
type WorkV2CardProgress struct {
	PhaseEnteredAt     int64
	DeploymentEvidence string
	NoDeploymentReason string
	// NoLandingReason is why the item's latest entry into deploying rested on
	// no landing (`--no-landing-reason`); empty when it rested on one. It is
	// read from that entry, not the latest event, so it outlives done.
	NoLandingReason string
}

func (s *AssignmentStore) WorkV2Relations(ctx context.Context, workIDs []string) (WorkV2Relations, error) {
	return s.workV2Relations(ctx, workIDs, true)
}

// WorkV2CardRelations withholds detail tables until a card is opened.
func (s *AssignmentStore) WorkV2CardRelations(ctx context.Context, workIDs []string) (WorkV2Relations, error) {
	return s.workV2Relations(ctx, workIDs, false)
}

func (s *AssignmentStore) workV2Relations(ctx context.Context, workIDs []string, details bool) (WorkV2Relations, error) {
	out := WorkV2Relations{
		Documents: map[string][]work.DocumentV2{}, Images: map[string][]work.ImageV2{},
		Steps: map[string][]work.StepV2{}, StepCounts: map[string]WorkV2StepCounts{},
		Claims: map[string]*work.CreatedViaV2{}, Progress: map[string]WorkV2CardProgress{},
	}
	if err := reading(); err != nil {
		return out, err
	}
	if len(workIDs) == 0 {
		return out, nil
	}
	list, err := json.Marshal(workIDs)
	if err != nil {
		return out, err
	}
	ids := string(list)
	progress, err := s.WorkV2CardProgress(ctx, workIDs)
	if err != nil {
		return out, err
	}
	out.Progress = progress

	if details {
		documents, err := s.base.Reader().QueryContext(ctx, `SELECT id,work_id,role,title,body,reference,position,version,created_at,updated_at
    FROM work_v2_documents WHERE work_id IN (SELECT value FROM json_each(?)) ORDER BY work_id,position,id`, ids)
		if err != nil {
			return out, err
		}
		for documents.Next() {
			var d work.DocumentV2
			var created, updated int64
			if err := documents.Scan(&d.ID, &d.WorkID, &d.Role, &d.Title, &d.Body, &d.Reference, &d.Position,
				&d.Version, &created, &updated); err != nil {
				documents.Close()
				return out, err
			}
			d.CreatedAt, d.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
			out.Documents[d.WorkID] = append(out.Documents[d.WorkID], d)
		}
		if err := documents.Err(); err != nil {
			documents.Close()
			return out, err
		}
		if err := documents.Close(); err != nil {
			return out, err
		}

		images, err := s.base.Reader().QueryContext(ctx, `SELECT `+workV2ImageColumns+`
    FROM work_v2_images WHERE work_id IN (SELECT value FROM json_each(?)) ORDER BY work_id,position,id`, ids)
		if err != nil {
			return out, err
		}
		for images.Next() {
			i, err := scanWorkV2Image(images)
			if err != nil {
				images.Close()
				return out, err
			}
			out.Images[i.WorkID] = append(out.Images[i.WorkID], i)
		}
		if err := images.Err(); err != nil {
			images.Close()
			return out, err
		}
		if err := images.Close(); err != nil {
			return out, err
		}

		steps, err := s.base.Reader().QueryContext(ctx, `SELECT id,work_id,title,done,position,created_by,completed_by,created_at,completed_at,version,cancelled_at,cancelled_by,cancel_reason
    FROM work_v2_steps WHERE work_id IN (SELECT value FROM json_each(?)) ORDER BY work_id,position,id`, ids)
		if err != nil {
			return out, err
		}
		for steps.Next() {
			st, err := scanWorkV2Step(steps)
			if err != nil {
				steps.Close()
				return out, err
			}
			out.Steps[st.WorkID] = append(out.Steps[st.WorkID], st)
		}
		if err := steps.Err(); err != nil {
			steps.Close()
			return out, err
		}
		if err := steps.Close(); err != nil {
			return out, err
		}

	}

	stepCounts, err := (&ItemStore{s.repository}).workV2StepCounts(ctx, ids)
	if err != nil {
		return out, err
	}
	out.StepCounts = stepCounts

	claims, err := s.base.Reader().QueryContext(ctx, `SELECT `+assignmentV2Columns+`
    FROM work_v2_assignments WHERE work_id IN (SELECT value FROM json_each(?))
      AND state='active' AND claimed_via <> '' ORDER BY work_id,created_at,id`, ids)
	if err != nil {
		return out, err
	}
	for claims.Next() {
		a, err := scanAssignmentV2(claims)
		if err != nil {
			claims.Close()
			return out, err
		}
		if _, exists := out.Claims[a.WorkID]; !exists {
			out.Claims[a.WorkID] = a.ClaimedVia
		}
	}
	if err := claims.Err(); err != nil {
		claims.Close()
		return out, err
	}
	if err := claims.Close(); err != nil {
		return out, err
	}
	return out, nil
}

// WorkV2CardProgress reads one latest phase event per item in a bounded page.
func (s *AssignmentStore) WorkV2CardProgress(ctx context.Context, workIDs []string) (map[string]WorkV2CardProgress, error) {
	out := map[string]WorkV2CardProgress{}
	if err := reading(); err != nil {
		return nil, err
	}
	if len(workIDs) == 0 {
		return out, nil
	}
	list, err := json.Marshal(workIDs)
	if err != nil {
		return nil, err
	}
	rows, err := s.base.Reader().QueryContext(ctx, `WITH latest AS (
		SELECT work_id, MAX(seq) AS seq FROM work_v2_events
		WHERE work_id IN (SELECT value FROM json_each(?)) AND kind='item.phase_changed'
		GROUP BY work_id
	), deploying AS (
		SELECT work_id, MAX(seq) AS seq FROM work_v2_events
		WHERE work_id IN (SELECT value FROM json_each(?)) AND kind='item.phase_changed'
		  AND json_valid(payload) AND json_extract(payload, '$.to')='deploying'
		GROUP BY work_id
	)
	SELECT e.work_id, e.at, e.payload, COALESCE((SELECT json_extract(d.payload, '$.no_landing_reason')
	  FROM work_v2_events d JOIN deploying ON deploying.seq=d.seq WHERE deploying.work_id=e.work_id), '')
	FROM work_v2_events e
	JOIN latest ON latest.seq=e.seq`, string(list), string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw, noLanding string
		var at int64
		if err := rows.Scan(&id, &at, &raw, &noLanding); err != nil {
			return nil, err
		}
		var change struct {
			Deployment         string `json:"deployment"`
			NoDeploymentReason string `json:"no_deployment_reason"`
		}
		if err := json.Unmarshal([]byte(raw), &change); err != nil {
			return nil, err
		}
		out[id] = WorkV2CardProgress{PhaseEnteredAt: at, DeploymentEvidence: change.Deployment,
			NoDeploymentReason: change.NoDeploymentReason, NoLandingReason: noLanding}
	}
	return out, rows.Err()
}

// WorkV2RootAssignmentsForSessions answers, for each of one assistant's
// conversations, the Root Assignment that opened it from a Board item, in one
// read. Existing-session assignments do not rename a conversation, and failed
// openings carry no usable session id. An empty projectPath matches every
// project: a conversation id already names one conversation, and a live row
// has no place, only a working directory that is where the process is now.
func (s *AssignmentStore) WorkV2RootAssignmentsForSessions(ctx context.Context, projectPath, assistant string, sessionIDs []string) (map[string]string, error) {
	if err := reading(); err != nil {
		return nil, err
	}
	out := map[string]string{}
	ids := make([]string, 0, len(sessionIDs))
	for _, id := range sessionIDs {
		if strings.TrimSpace(id) != "" {
			ids = append(ids, id)
		}
	}
	if strings.TrimSpace(assistant) == "" || len(ids) == 0 {
		return out, nil
	}
	// One JSON parameter, so the number of conversations on screen is not a
	// number of SQL variables.
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT a.session_id, a.root_assignment_id
		FROM work_v2_assignments a JOIN work_v2_items i ON i.id=a.work_id
		WHERE a.session_id IN (SELECT value FROM json_each(?)) AND a.assistant=? AND (?='' OR i.project_path=?)
		  AND a.mode='new_session' AND a.root_assignment_id<>'' AND a.state IN ('active','released')
		ORDER BY a.updated_at DESC, a.rowid DESC`, string(list), assistant, projectPath, projectPath)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var session, rootAssignment string
		if err := rows.Scan(&session, &rootAssignment); err != nil {
			return nil, err
		}
		if _, seen := out[session]; !seen {
			out[session] = rootAssignment
		}
	}
	return out, rows.Err()
}

// EpicRootParent is the stable visual relationship recorded when an Epic
// owner assigned a child item to a new, independently owned Root Session.
// The owner's conversation is taken from the assignment actor, not the
// Epic's current owner, which may change after this Root was opened.
type EpicRootParent struct {
	OwnerSession string
	EpicID       string
}

func (s *AssignmentStore) WorkV2EpicRootParentsForSessions(ctx context.Context, assistant string, sessionIDs []string) (map[string]EpicRootParent, error) {
	if err := reading(); err != nil {
		return nil, err
	}
	out := map[string]EpicRootParent{}
	if assistant == "" || len(sessionIDs) == 0 {
		return out, nil
	}
	ids, err := json.Marshal(sessionIDs)
	if err != nil {
		return nil, err
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT a.session_id, a.human_actor, i.parent_id
		FROM work_v2_assignments a JOIN work_v2_items i ON i.id=a.work_id
		JOIN work_v2_items epic ON epic.id=i.parent_id AND epic.kind='epic' AND epic.project_id=i.project_id
		WHERE a.session_id IN (SELECT value FROM json_each(?)) AND a.assistant=?
		  AND a.mode='new_session' AND a.root_assignment_id<>''
		  AND a.state IN ('active','released') AND i.parent_id<>''
		  AND substr(a.human_actor,1,?)=?
		ORDER BY a.updated_at DESC, a.rowid DESC`, string(ids), assistant, len(work.ActorEpicOwner), work.ActorEpicOwner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sessionID, actor, epicID string
		if err := rows.Scan(&sessionID, &actor, &epicID); err != nil {
			return nil, err
		}
		owner := strings.TrimPrefix(actor, work.ActorEpicOwner)
		if owner != "" && owner != sessionID {
			if _, seen := out[sessionID]; !seen {
				out[sessionID] = EpicRootParent{OwnerSession: owner, EpicID: epicID}
			}
		}
	}
	return out, rows.Err()
}

func (s *AssignmentStore) WorkV2Events(ctx context.Context, workID string, after int64, limit int) ([]work.EventV2, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT seq, work_id, kind, actor, previous_version, next_version, payload, at
    FROM work_v2_events WHERE work_id=? AND seq>? ORDER BY seq LIMIT ?`, workID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.EventV2{}
	for rows.Next() {
		var e work.EventV2
		var at int64
		if err := rows.Scan(&e.Seq, &e.WorkID, &e.Kind, &e.Actor, &e.PreviousVersion, &e.NextVersion, &e.Payload, &at); err != nil {
			return nil, err
		}
		e.At = time.Unix(at, 0)
		out = append(out, e)
	}
	return out, rows.Err()
}
