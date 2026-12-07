package squadstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
)

// MaxSquadSnapshotBytes bounds the complete, immutable launch document. The
// component limits for persona, handbook, and skill text are checked by their
// owners before this final bound is reached.
const MaxSquadSnapshotBytes = 1 << 20

// MaxSquadRecoveryRows is one inventory pass's pending-intent scan budget.
const MaxSquadRecoveryRows = 256

var (
	ErrSquadSnapshotTooLarge  = errors.New("squad_snapshot_too_large")
	ErrSquadLaunchUnknown     = errors.New("squad_launch_unknown")
	ErrSquadLaunchConflict    = errors.New("squad_launch_conflict")
	ErrSquadConversationTaken = errors.New("squad_conversation_taken")
)

const squadLaunchSchema = `
CREATE TABLE IF NOT EXISTS squad_snapshots (
  id TEXT PRIMARY KEY,
  document BLOB NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS squad_launches (
  id TEXT PRIMARY KEY,
  snapshot_id TEXT NOT NULL REFERENCES squad_snapshots(id),
  actor_hash TEXT NOT NULL UNIQUE,
  terminal_id TEXT NOT NULL DEFAULT '',
  conversation_id TEXT,
  resume_of TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL CHECK(state IN ('pending','bound','failed')),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS squad_launches_snapshot ON squad_launches(snapshot_id);
CREATE INDEX IF NOT EXISTS squad_launches_conversation ON squad_launches(conversation_id);
`

func EnsureLaunchSchema(db *sql.DB) error {
	if _, err := db.Exec(squadLaunchSchema); err != nil {
		return err
	}
	return openSquadEvents(db)
}

// SquadLaunch is the pending intent persisted before a terminal opens.
// ActorCapability is returned once for a private launch file; only its digest
// is kept in SQLite. It must not be logged or returned to a browser.
type SquadLaunch struct {
	ID              string
	SnapshotID      string
	ActorCapability string
}

type SquadActor struct {
	LaunchID       string
	SnapshotID     string
	TerminalID     string
	ConversationID string
	DefinitionID   string
	ScopeID        string
}

// SquadSessionBinding is the durable authority for a live terminal's role and
// scope. A conversation ID alone is insufficient when the same conversation
// has been resumed in another terminal.
type SquadSessionBinding struct {
	TerminalID     string `json:"session_id"`
	ConversationID string `json:"conversation_id"`
	SnapshotID     string `json:"snapshot_id"`
	DefinitionID   string `json:"definition_id"`
	ScopeID        string `json:"scope_id"`
}

func (s *LaunchStore) SquadBindingForSession(ctx context.Context, terminalID, conversationID string) (SquadSessionBinding, bool, error) {
	if terminalID == "" || conversationID == "" {
		return SquadSessionBinding{}, false, nil
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT l.terminal_id,l.conversation_id,l.snapshot_id,s.document
		FROM squad_launches l JOIN squad_snapshots s ON s.id=l.snapshot_id
		WHERE l.terminal_id=? AND l.conversation_id=? AND l.state='bound' LIMIT 2`, terminalID, conversationID)
	if err != nil {
		return SquadSessionBinding{}, false, sqlitedb.Classify(err)
	}
	defer rows.Close()
	if !rows.Next() {
		return SquadSessionBinding{}, false, sqlitedb.Classify(rows.Err())
	}
	var binding SquadSessionBinding
	var document []byte
	if err := rows.Scan(&binding.TerminalID, &binding.ConversationID, &binding.SnapshotID, &document); err != nil {
		return SquadSessionBinding{}, false, sqlitedb.Classify(err)
	}
	if rows.Next() {
		return SquadSessionBinding{}, false, ErrSquadLaunchConflict
	}
	if err := rows.Err(); err != nil {
		return SquadSessionBinding{}, false, sqlitedb.Classify(err)
	}
	var identity struct {
		DefinitionID string `json:"definition_id"`
		ScopeID      string `json:"scope_id"`
	}
	if err := json.Unmarshal(document, &identity); err != nil || identity.DefinitionID == "" || identity.ScopeID == "" {
		return SquadSessionBinding{}, false, errors.New("invalid_squad_snapshot_identity")
	}
	binding.DefinitionID, binding.ScopeID = identity.DefinitionID, identity.ScopeID
	return binding, true, nil
}

// SquadRoleForLaunch reads the immutable role only when the current process's
// launch ID belongs to this terminal. It also works before conversation binding.
func (s *LaunchStore) SquadRoleForLaunch(ctx context.Context, launchID, terminalID string) (string, error) {
	if launchID == "" || terminalID == "" {
		return "", nil
	}
	var document []byte
	var snapshotID string
	err := s.base.Reader().QueryRowContext(ctx, `SELECT s.document,s.id FROM squad_launches l
		JOIN squad_snapshots s ON s.id=l.snapshot_id
		WHERE l.id=? AND l.terminal_id=? AND l.state!='failed'`, launchID, terminalID).Scan(&document, &snapshotID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", sqlitedb.Classify(err)
	}
	sum := sha256.Sum256(document)
	if hex.EncodeToString(sum[:]) != snapshotID {
		return "", errors.New("squad_snapshot_digest_mismatch")
	}
	var identity struct {
		DefinitionID string `json:"definition_id"`
	}
	if err := json.Unmarshal(document, &identity); err != nil || identity.DefinitionID == "" {
		return "", errors.New("invalid_squad_snapshot_identity")
	}
	return identity.DefinitionID, nil
}

func RandomLaunchValue(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func newSquadIdentity() (string, string, string, error) {
	launchID, err := RandomLaunchValue(16)
	if err != nil {
		return "", "", "", err
	}
	capability, err := RandomLaunchValue(32)
	if err != nil {
		return "", "", "", err
	}
	sum := sha256.Sum256([]byte(capability))
	return launchID, capability, hex.EncodeToString(sum[:]), nil
}

// PrepareSquadLaunch stores the exact launch document and a pending intent in
// one transaction. A matching document reuses its content-addressed snapshot
// while each launch receives a different identity and capability.
func (s *LaunchStore) PrepareSquadLaunch(ctx context.Context, document json.RawMessage) (SquadLaunch, error) {
	if !json.Valid(document) || len(document) == 0 {
		return SquadLaunch{}, errors.New("invalid_squad_snapshot")
	}
	if len(document) > MaxSquadSnapshotBytes {
		return SquadLaunch{}, ErrSquadSnapshotTooLarge
	}
	sum := sha256.Sum256(document)
	snapshotID := hex.EncodeToString(sum[:])
	launchID, capability, capHash, err := newSquadIdentity()
	if err != nil {
		return SquadLaunch{}, err
	}
	now := time.Now().Unix()
	tx, err := s.base.Writer().BeginTx(ctx, nil)
	if err != nil {
		return SquadLaunch{}, sqlitedb.Classify(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO squad_snapshots(id,document,created_at)
		VALUES(?,?,?) ON CONFLICT(id) DO NOTHING`, snapshotID, []byte(document), now); err != nil {
		return SquadLaunch{}, sqlitedb.Classify(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO squad_launches
		(id,snapshot_id,actor_hash,state,created_at,updated_at) VALUES(?,?,?,'pending',?,?)`,
		launchID, snapshotID, capHash, now, now); err != nil {
		return SquadLaunch{}, sqlitedb.Classify(err)
	}
	if err := tx.Commit(); err != nil {
		return SquadLaunch{}, sqlitedb.Classify(err)
	}
	return SquadLaunch{ID: launchID, SnapshotID: snapshotID, ActorCapability: capability}, nil
}

// PrepareSquadResume creates a new launch capability for an existing provider
// conversation while retaining its original snapshot. It cannot substitute
// current catalog or Project settings for the historical document.
func (s *LaunchStore) PrepareSquadResume(ctx context.Context, conversationID string) (SquadLaunch, error) {
	if conversationID == "" {
		return SquadLaunch{}, ErrSquadLaunchUnknown
	}
	launchID, capability, capHash, err := newSquadIdentity()
	if err != nil {
		return SquadLaunch{}, err
	}
	tx, err := s.base.Writer().BeginTx(ctx, nil)
	if err != nil {
		return SquadLaunch{}, sqlitedb.Classify(err)
	}
	defer tx.Rollback()
	var snapshotID string
	err = tx.QueryRowContext(ctx, `SELECT snapshot_id FROM squad_launches
		WHERE conversation_id=? AND state='bound' ORDER BY created_at,id LIMIT 1`, conversationID).Scan(&snapshotID)
	if errors.Is(err, sql.ErrNoRows) {
		return SquadLaunch{}, ErrSquadLaunchUnknown
	}
	if err != nil {
		return SquadLaunch{}, sqlitedb.Classify(err)
	}
	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `INSERT INTO squad_launches
		(id,snapshot_id,actor_hash,resume_of,state,created_at,updated_at)
		VALUES(?,?,?,?,'pending',?,?)`, launchID, snapshotID, capHash, conversationID, now, now); err != nil {
		return SquadLaunch{}, sqlitedb.Classify(err)
	}
	if err := tx.Commit(); err != nil {
		return SquadLaunch{}, sqlitedb.Classify(err)
	}
	return SquadLaunch{ID: launchID, SnapshotID: snapshotID, ActorCapability: capability}, nil
}

// RecordSquadTerminal makes the first successful terminal creation durable.
// A repeat with the same ID is idempotent; a different ID never replaces it.
func (s *LaunchStore) RecordSquadTerminal(ctx context.Context, launchID, terminalID string) error {
	if launchID == "" || terminalID == "" {
		return ErrSquadLaunchConflict
	}
	result, err := s.base.Writer().ExecContext(ctx, `UPDATE squad_launches SET terminal_id=?,updated_at=?
		WHERE id=? AND state='pending' AND terminal_id=''`, terminalID, time.Now().Unix(), launchID)
	if err != nil {
		return sqlitedb.Classify(err)
	}
	if n, _ := result.RowsAffected(); n == 1 {
		return nil
	}
	var existing, state string
	err = s.base.Reader().QueryRowContext(ctx, `SELECT terminal_id,state FROM squad_launches WHERE id=?`, launchID).Scan(&existing, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSquadLaunchUnknown
	}
	if err != nil {
		return sqlitedb.Classify(err)
	}
	if existing == terminalID && state != "failed" {
		return nil
	}
	return ErrSquadLaunchConflict
}

// BindSquadConversation attaches a provider conversation once to a terminal
// that was recorded. A duplicate conversation across launches is refused.
func (s *LaunchStore) BindSquadConversation(ctx context.Context, launchID, conversationID string) error {
	if launchID == "" || conversationID == "" {
		return ErrSquadLaunchConflict
	}
	tx, err := s.base.Writer().BeginTx(ctx, nil)
	if err != nil {
		return sqlitedb.Classify(err)
	}
	defer tx.Rollback()
	var snapshotID, terminalID, resumeOf, state string
	var existing sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT snapshot_id,terminal_id,resume_of,state,conversation_id
		FROM squad_launches WHERE id=?`, launchID).Scan(&snapshotID, &terminalID, &resumeOf, &state, &existing)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSquadLaunchUnknown
	}
	if err != nil {
		return sqlitedb.Classify(err)
	}
	if existing.Valid && existing.String == conversationID {
		return nil
	}
	if existing.Valid || state != "pending" || terminalID == "" || (resumeOf != "" && resumeOf != conversationID) {
		return ErrSquadLaunchConflict
	}
	var originalSnapshot string
	err = tx.QueryRowContext(ctx, `SELECT snapshot_id FROM squad_launches
		WHERE conversation_id=? AND state='bound' ORDER BY created_at,id LIMIT 1`, conversationID).Scan(&originalSnapshot)
	if err == nil {
		if resumeOf == "" {
			return ErrSquadConversationTaken
		}
		if originalSnapshot != snapshotID {
			return ErrSquadLaunchConflict
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		if resumeOf != "" {
			return ErrSquadLaunchConflict
		}
	} else {
		return sqlitedb.Classify(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE squad_launches
		SET conversation_id=?,state='bound',updated_at=? WHERE id=?`, conversationID, time.Now().Unix(), launchID); err != nil {
		return sqlitedb.Classify(err)
	}
	return sqlitedb.Classify(tx.Commit())
}

// RebindSquadConversation follows a new provider conversation observed in the
// same launch process and terminal. Resumed launches keep their original ID.
func (s *LaunchStore) RebindSquadConversation(ctx context.Context, launchID, terminalID, conversationID string) error {
	if launchID == "" || terminalID == "" || conversationID == "" {
		return ErrSquadLaunchConflict
	}
	tx, err := s.base.Writer().BeginTx(ctx, nil)
	if err != nil {
		return sqlitedb.Classify(err)
	}
	defer tx.Rollback()
	var heldTerminal, heldConversation, resumeOf, state string
	err = tx.QueryRowContext(ctx, `SELECT terminal_id,conversation_id,resume_of,state FROM squad_launches WHERE id=?`, launchID).
		Scan(&heldTerminal, &heldConversation, &resumeOf, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSquadLaunchUnknown
	}
	if err != nil {
		return sqlitedb.Classify(err)
	}
	if state != "bound" || heldTerminal != terminalID {
		return ErrSquadLaunchConflict
	}
	if heldConversation == conversationID || resumeOf != "" {
		return nil
	}
	var taken int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM squad_launches WHERE conversation_id=? AND state='bound' AND id<>? LIMIT 1`, conversationID, launchID).Scan(&taken)
	if err == nil {
		return ErrSquadConversationTaken
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return sqlitedb.Classify(err)
	}
	result, err := tx.ExecContext(ctx, `UPDATE squad_launches SET conversation_id=?,updated_at=? WHERE id=? AND terminal_id=? AND conversation_id=? AND state='bound'`,
		conversationID, time.Now().Unix(), launchID, terminalID, heldConversation)
	if err != nil {
		return sqlitedb.Classify(err)
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		return ErrSquadLaunchConflict
	}
	return sqlitedb.Classify(tx.Commit())
}

// SquadSnapshotForConversation returns the original document, never current
// settings. Absence tells the caller to use explicit legacy_unsnapshotted mode.
func (s *LaunchStore) SquadSnapshotForConversation(ctx context.Context, conversationID string) (json.RawMessage, string, bool, error) {
	var document []byte
	var snapshotID string
	err := s.base.Reader().QueryRowContext(ctx, `SELECT s.document,s.id FROM squad_launches l
		JOIN squad_snapshots s ON s.id=l.snapshot_id
		WHERE l.conversation_id=? AND l.state='bound'
		ORDER BY l.created_at,l.id LIMIT 1`, conversationID).Scan(&document, &snapshotID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, sqlitedb.Classify(err)
	}
	sum := sha256.Sum256(document)
	if hex.EncodeToString(sum[:]) != snapshotID {
		return nil, "", false, fmt.Errorf("squad snapshot %s digest mismatch", snapshotID)
	}
	return json.RawMessage(document), snapshotID, true, nil
}

func (s *LaunchStore) SquadLargestSnapshotBytes(ctx context.Context) (int64, error) {
	var bytes int64
	err := s.base.Reader().QueryRowContext(ctx, `SELECT COALESCE(MAX(LENGTH(document)),0) FROM squad_snapshots`).Scan(&bytes)
	return bytes, sqlitedb.Classify(err)
}

// AuthenticateSquadActor accepts only a bound launch's capability. The
// machine token and a caller-supplied conversation ID are never sufficient.
func (s *LaunchStore) AuthenticateSquadActor(ctx context.Context, capability string) (SquadActor, bool, error) {
	if capability == "" {
		return SquadActor{}, false, nil
	}
	sum := sha256.Sum256([]byte(capability))
	var actor SquadActor
	var document []byte
	err := s.base.Reader().QueryRowContext(ctx, `SELECT l.id,l.snapshot_id,l.terminal_id,l.conversation_id,s.document
		FROM squad_launches l JOIN squad_snapshots s ON s.id=l.snapshot_id
		WHERE l.actor_hash=? AND l.state='bound'`, hex.EncodeToString(sum[:])).Scan(
		&actor.LaunchID, &actor.SnapshotID, &actor.TerminalID, &actor.ConversationID, &document)
	if errors.Is(err, sql.ErrNoRows) {
		return SquadActor{}, false, nil
	}
	if err != nil {
		return SquadActor{}, false, sqlitedb.Classify(err)
	}
	var identity struct {
		DefinitionID string `json:"definition_id"`
		ScopeID      string `json:"scope_id"`
	}
	if err := json.Unmarshal(document, &identity); err != nil || identity.DefinitionID == "" || identity.ScopeID == "" {
		return SquadActor{}, false, ErrSquadActorUnauthorized
	}
	actor.DefinitionID, actor.ScopeID = identity.DefinitionID, identity.ScopeID
	return actor, true, nil
}

// SquadHasLaunchForSession distinguishes an ordinary Session from a squad
// launch on its terminal. A pending launch has no conversation identity yet,
// so it blocks fallback; a bound launch belongs only to its conversation.
func (s *LaunchStore) SquadHasLaunchForSession(ctx context.Context, terminalID, conversationID string) (bool, error) {
	if terminalID == "" {
		return false, nil
	}
	var exists int
	err := s.base.Reader().QueryRowContext(ctx, `SELECT 1 FROM squad_launches
		WHERE terminal_id=? AND (state='pending' OR (state='bound' AND conversation_id=?)) LIMIT 1`, terminalID, conversationID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return exists == 1, sqlitedb.Classify(err)
}

// FailSquadLaunch records an opening that never produced a terminal. An
// intent with a terminal remains pending for recovery instead of being lost.
func (s *LaunchStore) FailSquadLaunch(ctx context.Context, launchID string) error {
	result, err := s.base.Writer().ExecContext(ctx, `UPDATE squad_launches SET state='failed',updated_at=?
		WHERE id=? AND state='pending' AND terminal_id=''`, time.Now().Unix(), launchID)
	if err != nil {
		return sqlitedb.Classify(err)
	}
	if n, _ := result.RowsAffected(); n == 1 {
		return nil
	}
	return ErrSquadLaunchConflict
}

type PendingSquadLaunch struct {
	ID         string
	TerminalID string
	CreatedAt  int64
}

func (s *LaunchStore) PendingSquadLaunches(ctx context.Context) ([]PendingSquadLaunch, error) {
	return s.PendingSquadLaunchesAfter(ctx, 0, "")
}

// PendingSquadLaunchesAfter reads one bounded page. The cursor is taken from
// the last row of the preceding page, even if that launch remains pending.
func (s *LaunchStore) PendingSquadLaunchesAfter(ctx context.Context, createdAt int64, id string) ([]PendingSquadLaunch, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT id,terminal_id,created_at FROM squad_launches
		WHERE state='pending' AND (created_at > ? OR (created_at = ? AND id > ?))
		ORDER BY created_at,id LIMIT ?`, createdAt, createdAt, id, MaxSquadRecoveryRows)
	if err != nil {
		return nil, sqlitedb.Classify(err)
	}
	defer rows.Close()
	var pending []PendingSquadLaunch
	for rows.Next() {
		var item PendingSquadLaunch
		if err := rows.Scan(&item.ID, &item.TerminalID, &item.CreatedAt); err != nil {
			return nil, sqlitedb.Classify(err)
		}
		pending = append(pending, item)
	}
	return pending, sqlitedb.Classify(rows.Err())
}
