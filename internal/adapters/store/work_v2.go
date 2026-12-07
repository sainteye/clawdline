package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/domain/work"
)

const workV2Schema = `
CREATE TABLE IF NOT EXISTS work_v2_items (
  id                TEXT PRIMARY KEY,
  project_id        TEXT NOT NULL,
  project_path      TEXT NOT NULL,
  kind              TEXT NOT NULL CHECK (kind IN ('feature','issue','epic','refactor','plan')),
  title             TEXT NOT NULL,
  description       TEXT NOT NULL,
  acceptance_criteria TEXT NOT NULL DEFAULT '',
  acceptance_version INTEGER NOT NULL DEFAULT 1,
  acceptance_digest TEXT NOT NULL DEFAULT 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
  phase             TEXT NOT NULL CHECK (phase IN ('created','assigning','assigned','implementing','verifying','merging','deploying','done','cancelled')),
  condition         TEXT NOT NULL DEFAULT '' CHECK (condition IN ('','blocked','waiting_user','owner_required','owner_offline','evidence_unknown','assignment_failed','assigned_unnotified')),
  user_action       TEXT NOT NULL DEFAULT '',
  decision_id       TEXT NOT NULL DEFAULT '',
  deployment_policy TEXT NOT NULL CHECK (deployment_policy IN ('required','not_required','agent_decides')),
  review_required   INTEGER NOT NULL DEFAULT 0 CHECK (review_required IN (0,1)),
  owner_session     TEXT NOT NULL DEFAULT '',
  created_by        TEXT NOT NULL,
  created_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL,
  closed_at         INTEGER,
  cycle             INTEGER NOT NULL DEFAULT 1,
  gate_snapshot_cycle INTEGER NOT NULL DEFAULT 0,
  gate_snapshot_at  INTEGER NOT NULL DEFAULT 0,
  planning_gate     INTEGER NOT NULL DEFAULT 0 CHECK (planning_gate IN (0,1)),
  verify_gate       INTEGER NOT NULL DEFAULT 0 CHECK (verify_gate IN (0,1)),
  cycle_base_commit TEXT NOT NULL DEFAULT '',
  version           INTEGER NOT NULL DEFAULT 1,
  created_via       TEXT NOT NULL DEFAULT '',
  parent_id         TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS work_v2_items_project ON work_v2_items(project_id, updated_at DESC, id);
CREATE INDEX IF NOT EXISTS work_v2_items_owner ON work_v2_items(owner_session, phase, updated_at DESC)
  WHERE owner_session <> '';
CREATE TABLE IF NOT EXISTS work_v2_assignments (
  id                 TEXT PRIMARY KEY,
  work_id            TEXT NOT NULL REFERENCES work_v2_items(id) ON DELETE CASCADE,
  mode               TEXT NOT NULL CHECK (mode IN ('existing_session','new_session')),
  session_id         TEXT NOT NULL DEFAULT '',
  terminal_id        TEXT NOT NULL DEFAULT '',
  assistant          TEXT NOT NULL DEFAULT '',
  model              TEXT NOT NULL DEFAULT '',
  state              TEXT NOT NULL CHECK (state IN ('assigning','active','released','failed')),
  human_actor        TEXT NOT NULL,
  root_assignment_id TEXT NOT NULL DEFAULT '',
  failure            TEXT NOT NULL DEFAULT '',
  created_at         INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL,
  released_at        INTEGER,
  claimed_via        TEXT NOT NULL DEFAULT '',
  persona            TEXT NOT NULL DEFAULT '',
  gate_previewed     INTEGER NOT NULL DEFAULT 0 CHECK (gate_previewed IN (0,1)),
  planning_gate      INTEGER NOT NULL DEFAULT 0 CHECK (planning_gate IN (0,1)),
  verify_gate        INTEGER NOT NULL DEFAULT 0 CHECK (verify_gate IN (0,1)),
  cycle_base_commit  TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS work_v2_one_active_assignment ON work_v2_assignments(work_id)
  WHERE state = 'active';
CREATE INDEX IF NOT EXISTS work_v2_assignment_session ON work_v2_assignments(session_id, state, updated_at DESC);
CREATE TABLE IF NOT EXISTS work_v2_documents (
  id         TEXT PRIMARY KEY,
  work_id    TEXT NOT NULL REFERENCES work_v2_items(id) ON DELETE CASCADE,
  role       TEXT NOT NULL CHECK (role IN ('spec','design','test','deploy','completion_report','other','plan','plan_review')),
  title      TEXT NOT NULL,
  body       TEXT NOT NULL DEFAULT '',
  reference  TEXT NOT NULL DEFAULT '',
  position   INTEGER NOT NULL,
  version    INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS work_v2_documents_item ON work_v2_documents(work_id, position, id);
CREATE TABLE IF NOT EXISTS work_v2_images (
  id         TEXT PRIMARY KEY,
  work_id    TEXT NOT NULL REFERENCES work_v2_items(id) ON DELETE CASCADE,
  title      TEXT NOT NULL,
  media_type TEXT NOT NULL CHECK (media_type IN ('image/png','image/jpeg')),
  sha256     TEXT NOT NULL,
  byte_count INTEGER NOT NULL,
  width      INTEGER NOT NULL,
  height     INTEGER NOT NULL,
  position   INTEGER NOT NULL,
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS work_v2_images_item ON work_v2_images(work_id, position, id);
CREATE TABLE IF NOT EXISTS work_v2_steps (
  id           TEXT PRIMARY KEY,
  work_id      TEXT NOT NULL REFERENCES work_v2_items(id) ON DELETE CASCADE,
  title        TEXT NOT NULL,
  done         INTEGER NOT NULL DEFAULT 0 CHECK (done IN (0,1)),
  position     INTEGER NOT NULL,
  created_by   TEXT NOT NULL,
  completed_by TEXT NOT NULL DEFAULT '',
  created_at   INTEGER NOT NULL,
  completed_at INTEGER,
  version      INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS work_v2_steps_item ON work_v2_steps(work_id, position, id);
CREATE TABLE IF NOT EXISTS work_v2_events (
  seq              INTEGER PRIMARY KEY AUTOINCREMENT,
  work_id          TEXT NOT NULL REFERENCES work_v2_items(id) ON DELETE CASCADE,
  kind             TEXT NOT NULL,
  actor            TEXT NOT NULL,
  previous_version INTEGER NOT NULL,
  next_version     INTEGER NOT NULL,
  payload          TEXT NOT NULL DEFAULT '{}',
  at               INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS work_v2_events_item ON work_v2_events(work_id, seq);
CREATE TABLE IF NOT EXISTS work_v2_phase_receipts (
  work_id         TEXT PRIMARY KEY REFERENCES work_v2_items(id) ON DELETE CASCADE,
  phase           TEXT NOT NULL,
  occurrence      INTEGER NOT NULL,
  entered_at      INTEGER NOT NULL,
  seen_occurrence INTEGER NOT NULL DEFAULT 0,
  seen_at         INTEGER
);
CREATE TRIGGER IF NOT EXISTS work_v2_events_no_update BEFORE UPDATE ON work_v2_events
  BEGIN SELECT RAISE(ABORT, 'work_v2_events_append_only'); END;
CREATE TRIGGER IF NOT EXISTS work_v2_events_no_delete BEFORE DELETE ON work_v2_events
  BEGIN SELECT RAISE(ABORT, 'work_v2_events_append_only'); END;
CREATE TABLE IF NOT EXISTS session_direct_todos (
  id           TEXT PRIMARY KEY,
  session_id   TEXT NOT NULL,
  text         TEXT NOT NULL,
  created_by   TEXT NOT NULL,
  created_at   INTEGER NOT NULL,
  sent_at      INTEGER,
  read_at      INTEGER,
  completed_at INTEGER,
  completed_by TEXT NOT NULL DEFAULT '',
  version      INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS session_direct_todos_owner ON session_direct_todos(session_id, completed_at, created_at, id);
-- One first-send reservation per existing to-do; cascade shares its lifecycle.
CREATE TABLE IF NOT EXISTS session_direct_todo_first_sends (
  todo_id TEXT PRIMARY KEY REFERENCES session_direct_todos(id) ON DELETE CASCADE,
  submitted INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS session_direct_todo_images (
  id         TEXT PRIMARY KEY,
  todo_id    TEXT NOT NULL REFERENCES session_direct_todos(id) ON DELETE CASCADE,
  title      TEXT NOT NULL,
  media_type TEXT NOT NULL CHECK (media_type IN ('image/png','image/jpeg')),
  sha256     TEXT NOT NULL,
  byte_count INTEGER NOT NULL,
  width      INTEGER NOT NULL,
  height     INTEGER NOT NULL,
  position   INTEGER NOT NULL,
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS session_direct_todo_images_todo ON session_direct_todo_images(todo_id, position, id);
CREATE TABLE IF NOT EXISTS work_v2_proposals (
  id                   TEXT PRIMARY KEY,
  project_id           TEXT NOT NULL,
  project_path         TEXT NOT NULL,
  kind                 TEXT NOT NULL CHECK (kind IN ('feature','issue','epic','refactor','plan')),
  title                TEXT NOT NULL,
  description          TEXT NOT NULL,
  reason               TEXT NOT NULL,
  suggested_acceptance TEXT NOT NULL DEFAULT '',
  session_id           TEXT NOT NULL,
  source_work_id       TEXT NOT NULL DEFAULT '',
  source_todo_id       TEXT NOT NULL DEFAULT '',
  state                TEXT NOT NULL CHECK (state IN ('pending','accepted','rejected')),
  accepted_work_id     TEXT NOT NULL DEFAULT '',
  created_at           INTEGER NOT NULL,
  resolved_at          INTEGER,
  version              INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS work_v2_proposals_state ON work_v2_proposals(state, created_at, id);
`

const (
	WorkV2OpenLimit       = 2_000
	WorkV2PlanningLimit   = 1_000
	WorkV2AssignmentLimit = 4_000
	WorkV2DocumentLimit   = 32
	WorkV2ImageLimit      = 6
	WorkV2ImageItemLimit  = 15 << 20
	WorkV2ImageTotalLimit = 512 << 20
	WorkV2StepLimit       = 128
	DirectTodoV2Limit     = 500
	WorkV2ProposalLimit   = 500
)

var (
	ErrNoWorkV2                 = errors.New("no such v2 work item")
	ErrWorkV2Full               = errors.New("v2 work items full")
	ErrPlanningV2Full           = errors.New("v2 planning items full")
	ErrDirectTodoFull           = errors.New("direct session todos full")
	ErrDirectTodoImagesFull     = errors.New("direct session todo images full")
	ErrDirectTodoImageBytesFull = errors.New("direct session todo image bytes full")
	ErrWorkV2DocsFull           = errors.New("v2 work documents full")
	ErrWorkV2ImagesFull         = errors.New("v2 work images full")
	ErrWorkV2ImageBytesFull     = errors.New("v2 work image bytes full")
	ErrWorkV2StepsFull          = errors.New("v2 work steps full")
	ErrWorkV2ProposalsFull      = errors.New("v2 work proposals full")
)

func openWorkV2(db *sql.DB) error {
	if _, err := db.Exec(workV2Schema + workV2DiscoverySchema); err != nil {
		return err
	}
	// Additive migration keeps existing open/completed rows unchanged and is
	// safe to resume after a partially applied migration.
	for _, column := range []struct{ name, definition string }{
		{"cancelled_at", "INTEGER"},
		{"cancelled_by", "TEXT NOT NULL DEFAULT ''"},
		{"cancel_reason", "TEXT NOT NULL DEFAULT ''"},
	} {
		has, err := hasColumn(db, "work_v2_steps", column.name)
		if err != nil {
			return err
		}
		if !has {
			if _, err := db.Exec("ALTER TABLE work_v2_steps ADD COLUMN " + column.name + " " + column.definition); err != nil {
				return err
			}
		}
	}
	if err := openWorkV2DiscoveryAndGates(db); err != nil {
		return err
	}
	if _, err := db.Exec(workV2IssueLinkSchema); err != nil {
		return err
	}
	// taken_at: a root Session took the person's unsent to-do at its own turn
	// boundary (the session_todo_auto_take setting). Older rows were never taken.
	hasTaken, err := hasColumn(db, "session_direct_todos", "taken_at")
	if err != nil {
		return err
	}
	if !hasTaken {
		if _, err := db.Exec(`ALTER TABLE session_direct_todos ADD COLUMN taken_at INTEGER`); err != nil {
			return err
		}
	}
	has, err := hasColumn(db, "work_v2_items", "user_action")
	if err != nil {
		return err
	}
	if !has {
		_, err = db.Exec(`ALTER TABLE work_v2_items ADD COLUMN user_action TEXT NOT NULL DEFAULT ''`)
		if err != nil {
			return err
		}
	}
	// Acceptance and per-cycle gates were added together. Older items start at
	// version one. An already-active Epic receives its exact person-authored
	// description as compatibility acceptance so its formerly valid reviewed
	// plan is not trapped by the newly introduced planning gate.
	// Only already-owned, non-terminal work receives a compatibility snapshot:
	// Epics retain their old plan gate and every other kind retains the old
	// ungated behaviour. Pending, unassigned and terminal rows stay unsnapped.
	columns := []struct {
		name, ddl string
	}{
		{"acceptance_criteria", `ALTER TABLE work_v2_items ADD COLUMN acceptance_criteria TEXT NOT NULL DEFAULT ''`},
		{"acceptance_version", `ALTER TABLE work_v2_items ADD COLUMN acceptance_version INTEGER NOT NULL DEFAULT 1`},
		{"acceptance_digest", `ALTER TABLE work_v2_items ADD COLUMN acceptance_digest TEXT NOT NULL DEFAULT 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855'`},
		{"gate_snapshot_cycle", `ALTER TABLE work_v2_items ADD COLUMN gate_snapshot_cycle INTEGER NOT NULL DEFAULT 0`},
		{"gate_snapshot_at", `ALTER TABLE work_v2_items ADD COLUMN gate_snapshot_at INTEGER NOT NULL DEFAULT 0`},
		{"planning_gate", `ALTER TABLE work_v2_items ADD COLUMN planning_gate INTEGER NOT NULL DEFAULT 0 CHECK (planning_gate IN (0,1))`},
		{"verify_gate", `ALTER TABLE work_v2_items ADD COLUMN verify_gate INTEGER NOT NULL DEFAULT 0 CHECK (verify_gate IN (0,1))`},
		{"cycle_base_commit", `ALTER TABLE work_v2_items ADD COLUMN cycle_base_commit TEXT NOT NULL DEFAULT ''`},
		// review_required is the person's "Needs independent review" switch on
		// a Feature; every item written before it reads unchecked.
		{"review_required", `ALTER TABLE work_v2_items ADD COLUMN review_required INTEGER NOT NULL DEFAULT 0 CHECK (review_required IN (0,1))`},
		// decision_id is the open decision an Agent's waiting_user points at;
		// every item written before it waits, if at all, on its user_action.
		{"decision_id", `ALTER TABLE work_v2_items ADD COLUMN decision_id TEXT NOT NULL DEFAULT ''`},
	}
	for _, column := range columns {
		if has, err = hasColumn(db, "work_v2_items", column.name); err != nil {
			return err
		} else if !has {
			if _, err = db.Exec(column.ddl); err != nil {
				return err
			}
		}
	}
	type legacyEpicAcceptance struct {
		id, criteria string
	}
	var legacyEpicAcceptances []legacyEpicAcceptance
	rows, err := db.Query(`SELECT id, description FROM work_v2_items
		WHERE gate_snapshot_cycle=0 AND owner_session<>'' AND kind='epic'
		  AND phase IN ('assigned','implementing','verifying','merging','deploying')`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var candidate legacyEpicAcceptance
		if err := rows.Scan(&candidate.id, &candidate.criteria); err != nil {
			rows.Close()
			return err
		}
		legacyEpicAcceptances = append(legacyEpicAcceptances, candidate)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err = db.Exec(`UPDATE work_v2_items
		SET gate_snapshot_cycle=cycle,
		    gate_snapshot_at=COALESCE((SELECT a.created_at FROM work_v2_assignments a
		      WHERE a.work_id=work_v2_items.id AND a.state='active' ORDER BY a.rowid DESC LIMIT 1), updated_at),
		    planning_gate=CASE WHEN kind='epic' THEN 1 ELSE 0 END,
		    verify_gate=0
		WHERE gate_snapshot_cycle=0 AND owner_session<>''
		  AND phase IN ('assigned','implementing','verifying','merging','deploying')`); err != nil {
		return err
	}
	for _, candidate := range legacyEpicAcceptances {
		if _, err = db.Exec(`UPDATE work_v2_items
			SET acceptance_criteria=?, acceptance_version=1, acceptance_digest=?
			WHERE id=?`, candidate.criteria, work.AcceptanceDigest(candidate.criteria), candidate.id); err != nil {
			return err
		}
	}
	// created_via is the person's message a Session created the item on
	// (work-system-v2 §2, amended 2026-09-25). Items written before it have
	// none, which reads as "created by a person or by nobody's message".
	if has, err = hasColumn(db, "work_v2_items", "created_via"); err != nil {
		return err
	} else if !has {
		if _, err = db.Exec(`ALTER TABLE work_v2_items ADD COLUMN created_via TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	// claimed_via is the person's message a Session claimed the item on;
	// assignments written before it were all made by a person.
	if has, err = hasColumn(db, "work_v2_assignments", "claimed_via"); err != nil {
		return err
	} else if !has {
		if _, err = db.Exec(`ALTER TABLE work_v2_assignments ADD COLUMN claimed_via TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	// persona is the built-in persona a new Session was opened as; assignments
	// written before it opened none. The catalog is closed in Go, not with a
	// CHECK, so a new persona needs no table rebuild.
	if has, err = hasColumn(db, "work_v2_assignments", "persona"); err != nil {
		return err
	} else if !has {
		if _, err = db.Exec(`ALTER TABLE work_v2_assignments ADD COLUMN persona TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	for _, column := range []struct{ name, ddl string }{
		{"gate_previewed", `ALTER TABLE work_v2_assignments ADD COLUMN gate_previewed INTEGER NOT NULL DEFAULT 0 CHECK (gate_previewed IN (0,1))`},
		{"planning_gate", `ALTER TABLE work_v2_assignments ADD COLUMN planning_gate INTEGER NOT NULL DEFAULT 0 CHECK (planning_gate IN (0,1))`},
		{"verify_gate", `ALTER TABLE work_v2_assignments ADD COLUMN verify_gate INTEGER NOT NULL DEFAULT 0 CHECK (verify_gate IN (0,1))`},
		{"cycle_base_commit", `ALTER TABLE work_v2_assignments ADD COLUMN cycle_base_commit TEXT NOT NULL DEFAULT ''`},
	} {
		if has, err = hasColumn(db, "work_v2_assignments", column.name); err != nil {
			return err
		} else if !has {
			if _, err = db.Exec(column.ddl); err != nil {
				return err
			}
		}
	}
	// parent_id is the Epic an item was broken out of by the Epic's owner
	// Session; items written before it have none. The index is made here,
	// after the column exists, not in the schema: on an old store the schema
	// runs before this column is added.
	if has, err = hasColumn(db, "work_v2_items", "parent_id"); err != nil {
		return err
	} else if !has {
		if _, err = db.Exec(`ALTER TABLE work_v2_items ADD COLUMN parent_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if _, err = db.Exec(`CREATE INDEX IF NOT EXISTS work_v2_items_parent ON work_v2_items(parent_id, phase)
    WHERE parent_id <> ''`); err != nil {
		return err
	}
	if err := usagestore.MigratePlaybookRuns(db); err != nil {
		return err
	}
	if err := migrateWorkV2DocumentRoles(db); err != nil {
		return err
	}
	// A store from before the pictures moved to files still has their bytes
	// in a `data` column; Open moves them out (openReferenceImages) and then
	// rebuilds the tables without it, which also widens a PNG-only
	// media-type CHECK to take a JPEG.
	return addReferenceImageHashColumns(db)
}

// migrateWorkV2DocumentRoles widens the CHECK on an existing document table:
// completion_report was added first, plan and plan_review (an Epic's gate)
// after it. SQLite cannot alter a CHECK in place, so keep every row while
// rebuilding the table. The schema call recreates the index after its old
// copy is dropped. A table whose CHECK already names plan_review is current,
// which makes a second open a no-op.
func migrateWorkV2DocumentRoles(db *sql.DB) error {
	var ddl string
	err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='work_v2_documents'`).Scan(&ddl)
	if err == sql.ErrNoRows || (err == nil && strings.Contains(ddl, "'plan_review'")) {
		return nil
	}
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	steps := []string{
		`DROP TABLE IF EXISTS work_v2_documents_before_role_change`,
		`ALTER TABLE work_v2_documents RENAME TO work_v2_documents_before_role_change`,
		`DROP INDEX IF EXISTS work_v2_documents_item`,
		workV2Schema,
		`INSERT INTO work_v2_documents (id,work_id,role,title,body,reference,position,version,created_at,updated_at)
		 SELECT id,work_id,role,title,body,reference,position,version,created_at,updated_at
		 FROM work_v2_documents_before_role_change ORDER BY rowid`,
		`DROP TABLE work_v2_documents_before_role_change`,
	}
	for _, step := range steps {
		if _, err := tx.Exec(step); err != nil {
			return fmt.Errorf("work_v2_documents.role: %w", err)
		}
	}
	return tx.Commit()
}

type WorkV2Tx struct {
	ctx   context.Context
	tx    *sql.Tx
	s     *Store
	wrote int64
	// added is the picture files this transaction wrote, dropped the ones
	// whose rows it deleted (work_v2_image_files.go settles both).
	added, dropped []imageRef
	// changes is the items and steps this transaction changed, told to the
	// Board's observer once it commits (work_cursors.go).
	changes []WorkV2Change
}

func (s *Store) WriteWorkV2(ctx context.Context, fn func(*WorkV2Tx) error) error {
	var t *WorkV2Tx
	err := s.write(ctx, func(tx *sql.Tx) (int64, error) {
		t = &WorkV2Tx{ctx: ctx, tx: tx, s: s}
		if err := fn(t); err != nil {
			return 0, err
		}
		return t.wrote, nil
	})
	s.settleImageFiles(ctx, t, err)
	if err == nil && t != nil {
		s.toldWorkV2(t.changes)
	}
	return err
}

func (t *WorkV2Tx) CompleteReceipt(k ReceiptKey, a ReceiptAnswer) error {
	if err := ledger.CompleteReceipt(t.ctx, t.tx, t.s.Owner(), k, a); err != nil {
		return err
	}
	t.wrote++
	return nil
}

// UpdateOpened keeps a broker record change in the same transaction as a
// Board item and its active assignment. A nil next row is an idempotent no-op.
func (t *WorkV2Tx) UpdateOpened(table, id string, change func(Opened) (*Opened, []Event, error)) (Opened, error) {
	name, err := proposalstore.OpenedTable(table)
	if err != nil {
		return Opened{}, err
	}
	cur, err := proposalstore.ScanOpened(t.tx.QueryRowContext(t.ctx,
		`SELECT id, state, record, created_at, updated_at FROM `+name+` WHERE id = ?`, id))
	if err != nil {
		return Opened{}, err
	}
	next, events, err := change(cur)
	if err != nil || next == nil {
		return cur, err
	}
	if _, err := t.tx.ExecContext(t.ctx,
		`UPDATE `+name+` SET state = ?, record = ?, updated_at = ? WHERE id = ?`,
		next.State, string(next.Record), next.UpdatedAt.Unix(), id); err != nil {
		return Opened{}, err
	}
	if err := ledger.InsertEvents(t.ctx, t.tx, events); err != nil {
		return Opened{}, err
	}
	t.wrote += 1 + int64(len(events))
	return *next, nil
}

// InvalidateWorkV2VerificationAuthorization is the store-side seam for the
// verification coordinator's rounds and PASS/override authorization. This
// core owns no round table yet, so there is nothing durable to stale here;
// the later coordinator slice implements the body without changing the app
// transitions that already call it inside their item transaction.
func (t *WorkV2Tx) InvalidateWorkV2VerificationAuthorization(prev, next work.ItemV2, reason string) error {
	return t.invalidateWorkGateAuthorization(prev, next, reason)
}

// AddEffect records an external effect in the same transaction as the work
// change that owes it. The caller runs the returned id only after this write
// commits; a daemon that stops first leaves the durable row to recovery.
func (t *WorkV2Tx) AddEffect(e Effect) (int64, error) {
	id, err := ledger.InsertEffect(t.ctx, t.tx, t.s.Owner(), e)
	if err != nil {
		return 0, err
	}
	t.wrote++
	return id, nil
}

// openWorkV2DiscoveryAndGates adds a round's short title, which arrived after
// its focus (older rounds keep none and the console shortens their focus),
// then opens the gate tables.
func openWorkV2DiscoveryAndGates(db *sql.DB) error {
	if has, err := hasColumn(db, "discovery_rounds", "title"); err != nil {
		return err
	} else if !has {
		if _, err := db.Exec(`ALTER TABLE discovery_rounds ADD COLUMN title TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	return openWorkV2Gates(db)
}
