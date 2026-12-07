package proposalstore

import (
	"database/sql"
	"fmt"
	"strings"
)

// EnsureSchema upgrades the participation tables in their original order.
func EnsureSchema(db *sql.DB) error {
	if err := widenProposalStates(db); err != nil {
		return err
	}
	if _, err := db.Exec(participationSchema); err != nil {
		return err
	}
	if err := requireDecisionWorkIDs(db); err != nil {
		return err
	}
	return widenDecisionStates(db)
}

// Where a person takes part (board-redesign §4, §8; design-decisions T4).
//
// Three tables beside the board's, in the same file, so that a person's
// answer, the work item it makes and the move that records it are one
// transaction (D02):
//
//   - `proposals` is every proposal and its answer. The server's answer to
//     "may the session ask" is a column, fixed when the row is made, so what
//     was decided and what the session then did can be counted against each
//     other (§4.4, `ask_true` and `asked_inline` in /v1/diagnostics). At most
//     one proposal of a line of work is pending: an index says so, not a
//     reader hoping;
//   - `decisions` is every question a session put to a person, with the
//     answer that stands if nobody gives one and when (DG-10);
//   - `digests` is the daily and weekly digest, one row each, keyed by the day
//     or the week, so a digest is written once however many passes see it
//     due.
//
// Answered proposals and closed decisions that belong to work are a person's
// answers — evidence — and are kept, like `moves`, on store.db. Rows from the
// retired question path that name no work are removed when the store opens;
// without their Board item they have no context and no longer have a reader.
// What waits for a person is bounded
// by its own register row (proposals.open, decisions.open), and each has an
// exit that needs nobody: a proposal's wait, a decision's due.

const participationSchema = `
CREATE TABLE IF NOT EXISTS proposals (
  id              TEXT    PRIMARY KEY,
  work_id         TEXT    NOT NULL,
  task_id         TEXT,
  session         TEXT    NOT NULL CHECK (session <> ''),
  source          TEXT    NOT NULL CHECK (source <> ''),
  project         TEXT    NOT NULL,
  title           TEXT    NOT NULL,
  signals         TEXT    NOT NULL CHECK (json_valid(signals)),
  effects         TEXT    NOT NULL CHECK (json_valid(effects)),
  ask             INTEGER NOT NULL CHECK (ask IN (0, 1)),
  ask_reason      TEXT    NOT NULL CHECK (ask_reason IN
                    ('human_present','human_absent','proposal_budget_exhausted','proposal_from_child','made_by_rule')),
  channel         TEXT    NOT NULL CHECK (channel IN ('session','to_confirm')),
  question        TEXT    NOT NULL DEFAULT '',
  state           TEXT    NOT NULL CHECK (state IN ('pending','answered','expired','withdrawn','resolved')),
  answer          TEXT    CHECK (answer IN ('track','later','no')),
  answered_by     TEXT,
  answered_at     INTEGER,
  created_at      INTEGER NOT NULL,
  expires_at      INTEGER NOT NULL,
  asked_inline_at INTEGER,
  withdrawn_reason TEXT   CHECK (withdrawn_reason IN
                    ('subject_tracked','subject_settled','rule_no_longer_applies')),
  withdrawn_at    INTEGER,
  resolution      TEXT,
  resolution_evidence TEXT,
  resolved_by     TEXT,
  resolved_at     INTEGER,
  version         INTEGER NOT NULL DEFAULT 0,
  CHECK ((state = 'answered') = (answer IS NOT NULL AND answered_at IS NOT NULL)),
  CHECK ((state = 'withdrawn') = (withdrawn_reason IS NOT NULL AND withdrawn_at IS NOT NULL)),
  CHECK ((state = 'resolved') = (resolution IS NOT NULL AND resolution <> '' AND
         resolution_evidence IS NOT NULL AND resolution_evidence <> '' AND
         resolved_by IS NOT NULL AND resolved_by <> '' AND resolved_at IS NOT NULL)),
  CHECK (ask = (channel = 'session'))
);
CREATE INDEX IF NOT EXISTS proposals_work ON proposals(work_id, created_at);
CREATE INDEX IF NOT EXISTS proposals_task ON proposals(task_id) WHERE task_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS proposals_state ON proposals(state, created_at);
CREATE INDEX IF NOT EXISTS proposals_asks ON proposals(ask, session, created_at);
CREATE UNIQUE INDEX IF NOT EXISTS proposals_one_pending ON proposals(work_id) WHERE state = 'pending';
CREATE TABLE IF NOT EXISTS decisions (
  id             TEXT    PRIMARY KEY,
  session        TEXT    NOT NULL CHECK (session <> ''),
  work_id        TEXT    NOT NULL CHECK (work_id <> ''),
  task_id        TEXT,
  project        TEXT    NOT NULL DEFAULT '',
  question       TEXT    NOT NULL CHECK (question <> ''),
  options        TEXT    NOT NULL CHECK (json_valid(options)),
  default_option TEXT    NOT NULL CHECK (default_option <> ''),
  blocking       INTEGER NOT NULL CHECK (blocking IN (0, 1)),
  state          TEXT    NOT NULL CHECK (state IN ('open','answered','defaulted','withdrawn')),
  answer         TEXT,
  answered_by    TEXT,
  answered_at    INTEGER,
  created_at     INTEGER NOT NULL,
  due_at         INTEGER NOT NULL,
  push           TEXT    NOT NULL CHECK (push IN
                   ('none','pending','sent','not_subscribed','over_budget','failed','unknown')),
  pushed_at      INTEGER,
  version        INTEGER NOT NULL DEFAULT 0,
  CHECK ((state IN ('open','withdrawn')) = (answer IS NULL)),
  CHECK (blocking = 1 OR push = 'none')
);
CREATE INDEX IF NOT EXISTS decisions_state ON decisions(state, due_at);
CREATE INDEX IF NOT EXISTS decisions_work ON decisions(work_id, state) WHERE work_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS decisions_push ON decisions(push, pushed_at);
CREATE TABLE IF NOT EXISTS digests (
  key        TEXT    PRIMARY KEY,
  kind       TEXT    NOT NULL CHECK (kind IN ('daily','weekly')),
  from_at    INTEGER NOT NULL,
  to_at      INTEGER NOT NULL,
  body       TEXT    NOT NULL CHECK (json_valid(body)),
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS digests_kind ON digests(kind, from_at);
CREATE INDEX IF NOT EXISTS moves_at ON moves(at);
`

// The last index is on the board's move log and is the digest's: a day's
// moves are read by their time, and without it that read is every move ever
// made.

// widenDecisionStates adds `withdrawn` — a question its Session stopped
// waiting on before anyone answered — to a decisions table written before it.
// SQLite cannot alter a CHECK, so the table is rebuilt under the current
// schema and every row is copied byte for byte. Expand-only: no row changes
// state, and a daemon from before it still reads every row it wrote.
func widenDecisionStates(db *sql.DB) error {
	var ddl string
	err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'decisions'`).Scan(&ddl)
	if err == sql.ErrNoRows || (err == nil && strings.Contains(ddl, "'withdrawn'")) {
		return nil
	}
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	steps := []string{
		`ALTER TABLE decisions RENAME TO decisions_before_withdrawn`,
		`DROP INDEX IF EXISTS decisions_state`,
		`DROP INDEX IF EXISTS decisions_work`,
		`DROP INDEX IF EXISTS decisions_push`,
		participationSchema,
		`INSERT INTO decisions (id, session, work_id, task_id, project, question, options, default_option,
			blocking, state, answer, answered_by, answered_at, created_at, due_at, push, pushed_at, version)
		 SELECT id, session, work_id, task_id, project, question, options, default_option,
			blocking, state, answer, answered_by, answered_at, created_at, due_at, push, pushed_at, version
		 FROM decisions_before_withdrawn`,
		`DROP TABLE decisions_before_withdrawn`,
	}
	for _, step := range steps {
		if _, err := tx.Exec(step); err != nil {
			return fmt.Errorf("decisions.state: %w", err)
		}
	}
	return tx.Commit()
}

// requireDecisionWorkIDs removes the last rows written before every question
// had to name the Board item that explains it, then makes that invariant true
// in SQLite as well as in OpenDecision. The rebuild is intentionally narrower
// than a general participation reset: every linked question and its answer is
// copied byte for byte, while only NULL or blank work_id rows are left behind.
func requireDecisionWorkIDs(db *sql.DB) error {
	var ddl string
	err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'decisions'`).Scan(&ddl)
	if err == sql.ErrNoRows || (err == nil && strings.Contains(ddl, "CHECK (work_id <> '')")) {
		return nil
	}
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	steps := []string{
		`ALTER TABLE decisions RENAME TO decisions_before_work_required`,
		`DROP INDEX IF EXISTS decisions_state`,
		`DROP INDEX IF EXISTS decisions_work`,
		`DROP INDEX IF EXISTS decisions_push`,
		participationSchema,
		`INSERT INTO decisions (id, session, work_id, task_id, project, question, options, default_option,
			blocking, state, answer, answered_by, answered_at, created_at, due_at, push, pushed_at, version)
		 SELECT id, session, work_id, task_id, project, question, options, default_option,
			blocking, state, answer, answered_by, answered_at, created_at, due_at, push, pushed_at, version
		 FROM decisions_before_work_required WHERE work_id IS NOT NULL AND TRIM(work_id) <> ''`,
		`DROP TABLE decisions_before_work_required`,
	}
	for _, step := range steps {
		if _, err := tx.Exec(step); err != nil {
			return fmt.Errorf("decisions.work_id: %w", err)
		}
	}
	return tx.Commit()
}

// widenProposalStates lets a store made before withdrawal or resolution
// record those terminal states.
//
// `CREATE TABLE IF NOT EXISTS` never revisits a table that exists, and a CHECK
// constraint cannot be altered, so a store that has been running since before
// either state would refuse it at the write. It is stated as what it wants,
// like the rest of migrate(): a table whose own DDL already names `resolved`
// and its evidence is left alone, so running it twice does nothing.
//
// The rows are carried over unchanged. Nothing here decides anything about a
// proposal; the sweep does that afterwards, from the same rules a new store
// uses.
func widenProposalStates(db *sql.DB) error {
	var ddl string
	err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'proposals'`).Scan(&ddl)
	if err == sql.ErrNoRows || (err == nil && strings.Contains(ddl, "'resolved'") &&
		strings.Contains(ddl, "resolution_evidence")) {
		return nil
	}
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	withdrawn := "NULL, NULL"
	if strings.Contains(ddl, "withdrawn_reason") {
		withdrawn = "withdrawn_reason, withdrawn_at"
	}
	steps := []string{
		`ALTER TABLE proposals RENAME TO proposals_before_resolution`,
		// The indexes followed the rename and still hold their names.
		`DROP INDEX IF EXISTS proposals_work`,
		`DROP INDEX IF EXISTS proposals_task`,
		`DROP INDEX IF EXISTS proposals_state`,
		`DROP INDEX IF EXISTS proposals_asks`,
		`DROP INDEX IF EXISTS proposals_one_pending`,
		participationSchema,
		`INSERT INTO proposals (id, work_id, task_id, session, source, project, title, signals, effects, ask,
			ask_reason, channel, question, state, answer, answered_by, answered_at, created_at, expires_at,
			asked_inline_at, withdrawn_reason, withdrawn_at, resolution, resolution_evidence, resolved_by, resolved_at,
			version)
		 SELECT id, work_id, task_id, session, source, project, title, signals, effects, ask, ask_reason, channel,
			question, state, answer, answered_by, answered_at, created_at, expires_at, asked_inline_at, ` + withdrawn + `,
			NULL, NULL, NULL, NULL, version FROM proposals_before_resolution`,
		`DROP TABLE proposals_before_resolution`,
	}
	for _, step := range steps {
		if _, err := tx.Exec(step); err != nil {
			return fmt.Errorf("proposals.states: %w", err)
		}
	}
	return tx.Commit()
}

// ——— Proposals ———
