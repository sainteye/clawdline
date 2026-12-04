// Package peerstore holds locally confirmed machine peer keys and grants.
// The Cloud API's account membership is never a substitute for these rows.
package peerstore

import (
	"context"
	"crypto/ecdh"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
	_ "modernc.org/sqlite"
)

const (
	PairLimit  = 128
	GrantLimit = 512
	InboxLimit = 512
	// One 512 KiB body plus its receipt fits the encrypted Cloud read frame.
	InboxPageLimit = 1
	OutboxLimit    = 512
	databaseFile   = "machine-peers-v1.sqlite"
)

var (
	ErrNotFound = errors.New("peer_record_not_found")
	ErrFull     = errors.New("peer_records_full")
	ErrRevoked  = errors.New("peer_record_revoked")
)

// Pair is installed only after both signatures and displayed fingerprints
// have been checked. PrivateKey is the local X25519 key's raw 32 bytes.
type Pair struct {
	ID                  string    `json:"id"`
	AccountID           string    `json:"account_id"`
	SourceMachineID     string    `json:"source_machine_id"`
	TargetMachineID     string    `json:"target_machine_id"`
	SourcePublicKey     string    `json:"source_public_key"`
	TargetPublicKey     string    `json:"target_public_key"`
	SourceFingerprint   string    `json:"source_fingerprint"`
	TargetFingerprint   string    `json:"target_fingerprint"`
	SourceEncryptionKey string    `json:"source_encryption_key"`
	TargetEncryptionKey string    `json:"target_encryption_key"`
	SourceSignature     string    `json:"source_signature"`
	TargetSignature     string    `json:"target_signature"`
	LocalPrivateKey     []byte    `json:"local_private_key"`
	ExpiresAt           time.Time `json:"expires_at"`
	RevokedAt           time.Time `json:"revoked_at,omitempty"`
}

type Grant struct {
	ID                   string                `json:"id"`
	PairID               string                `json:"pair_id"`
	Source               agenthandoff.Endpoint `json:"source"`
	Target               agenthandoff.Endpoint `json:"target"`
	SourceKeyFingerprint string                `json:"source_key_fingerprint"`
	AllowMessage         bool                  `json:"allow_message"`
	AllowHandoff         bool                  `json:"allow_handoff"`
	ExpiresAt            time.Time             `json:"expires_at"`
	RevokedAt            time.Time             `json:"revoked_at,omitempty"`
}

// InboxItem is a structured peer message or handoff, separate from chat.
// Reading this row alone does not prove that an Agent observed it.
type InboxItem struct {
	Request agenthandoff.Request `json:"request"`
	Body    string               `json:"body"`
	At      time.Time            `json:"at"`
	ReadAt  time.Time            `json:"read_at,omitempty"`
}

// OutboxItem is source-side evidence only. It never claims target execution.
type OutboxItem struct {
	Request        agenthandoff.Request `json:"request"`
	RelayAccepted  string               `json:"relay_accepted"`
	RelayDelivered string               `json:"relay_delivered"`
	RelayConflict  bool                 `json:"relay_conflict,omitempty"`
	At             time.Time            `json:"at"`
}

// TaskStartOutboxItem records source-side submission and relay evidence. It
// does not claim that the target machine opened a Session or observed work.
type TaskStartOutboxItem struct {
	Start            agenthandoff.TaskStart `json:"start"`
	Frame            []byte                 `json:"frame"`
	TargetSessionID  string                 `json:"target_session_id,omitempty"`
	TargetGeneration string                 `json:"target_generation,omitempty"`
	RelayAccepted    string                 `json:"relay_accepted"`
	RelayDelivered   string                 `json:"relay_delivered"`
	RelayConflict    bool                   `json:"relay_conflict,omitempty"`
	At               time.Time              `json:"at"`
}

// RemoteTask is the target machine's local task record. A claimed task whose
// opening is unknown is never started again merely because its sender retries.
type RemoteTask struct {
	Start            agenthandoff.TaskStart `json:"start"`
	Body             string                 `json:"body"`
	State            string                 `json:"state"`
	TargetSessionID  string                 `json:"target_session_id,omitempty"`
	TargetGeneration string                 `json:"target_generation,omitempty"`
	Result           string                 `json:"result,omitempty"`
	At               time.Time              `json:"at"`
}

// TaskEventRecord keeps an encrypted outbound frame for exact retry or a
// decrypted inbound body for the owning Agent to read. Relay delivery alone
// never marks the recipient Session as observed.
type TaskEventRecord struct {
	Event           agenthandoff.TaskEvent `json:"event"`
	Direction       string                 `json:"direction"`
	Body            string                 `json:"body,omitempty"`
	Frame           []byte                 `json:"frame,omitempty"`
	RelayDelivered  string                 `json:"relay_delivered,omitempty"`
	NoticeDelivered bool                   `json:"notice_delivered,omitempty"`
	ObservedAt      time.Time              `json:"observed_at,omitempty"`
	AcknowledgedAt  time.Time              `json:"acknowledged_at,omitempty"`
	At              time.Time              `json:"at"`
}

type Store struct{ db *sql.DB }

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	directory, err := os.Lstat(dir)
	if err != nil || !directory.IsDir() || directory.Mode()&os.ModeSymlink != 0 || directory.Mode().Perm()&0077 != 0 {
		return nil, errors.New("peer_store_directory_not_private")
	}
	path := filepath.Join(dir, databaseFile)
	if prior, err := os.Lstat(path); err == nil {
		if !prior.Mode().IsRegular() || prior.Mode().Perm()&0077 != 0 {
			return nil, errors.New("peer_store_file_not_private")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, statement := range append([]string{
		"PRAGMA busy_timeout=5000",
		"CREATE TABLE IF NOT EXISTS peer_pairs (id TEXT PRIMARY KEY, body BLOB NOT NULL)",
		"CREATE TABLE IF NOT EXISTS peer_grants (id TEXT PRIMARY KEY, pair_id TEXT NOT NULL, body BLOB NOT NULL)",
		"CREATE INDEX IF NOT EXISTS peer_grants_pair ON peer_grants(pair_id)",
		"CREATE TABLE IF NOT EXISTS peer_inbox (id TEXT PRIMARY KEY, target_session TEXT NOT NULL, body BLOB NOT NULL)",
		"CREATE INDEX IF NOT EXISTS peer_inbox_target ON peer_inbox(target_session)",
		"CREATE TABLE IF NOT EXISTS peer_outbox (id TEXT PRIMARY KEY, body BLOB NOT NULL)",
		"CREATE TABLE IF NOT EXISTS peer_task_starts (id TEXT PRIMARY KEY, request_id TEXT NOT NULL UNIQUE, body BLOB NOT NULL)",
		"CREATE TABLE IF NOT EXISTS peer_remote_tasks (id TEXT PRIMARY KEY, request_id TEXT NOT NULL UNIQUE, body BLOB NOT NULL)",
		"CREATE TABLE IF NOT EXISTS peer_task_events (id TEXT PRIMARY KEY, task_id TEXT NOT NULL, request_id TEXT NOT NULL UNIQUE, direction TEXT NOT NULL, kind TEXT NOT NULL, body BLOB NOT NULL)",
		"CREATE INDEX IF NOT EXISTS peer_task_events_task ON peer_task_events(task_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS peer_task_finish_once ON peer_task_events(task_id,direction,kind) WHERE kind='finish'",
	}, peerTombstoneDDL...) {
		if _, err := db.Exec(statement); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

type Usage struct {
	Pairs, Grants, Inbox, Outbox int64
}

// ReadUsage leaves an unused Cloud peer store absent. An existing store that
// cannot be read is an unknown measurement, never a claimed empty one.
func ReadUsage(ctx context.Context, dir string) (Usage, error) {
	if _, err := os.Lstat(filepath.Join(dir, databaseFile)); errors.Is(err, os.ErrNotExist) {
		return Usage{}, nil
	} else if err != nil {
		return Usage{}, err
	}
	st, err := Open(dir)
	if err != nil {
		return Usage{}, err
	}
	defer st.Close()
	var usage Usage
	err = st.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM peer_pairs), (SELECT COUNT(*) FROM peer_grants),
		(SELECT COUNT(*) FROM peer_inbox) + (SELECT COUNT(*) FROM peer_remote_tasks)
			+ (SELECT COUNT(*) FROM peer_task_events WHERE direction='in'),
		(SELECT COUNT(*) FROM peer_outbox) + (SELECT COUNT(*) FROM peer_task_starts)
			+ (SELECT COUNT(*) FROM peer_task_events WHERE direction='out')`).
		Scan(&usage.Pairs, &usage.Grants, &usage.Inbox, &usage.Outbox)
	return usage, err
}

// SavePending keeps the source's private X25519 key after the Cloud start
// receipt. The source later reads the accepted transcript and promotes this
// same row. An absent receipt leaves no valid pair.
func (s *Store) SavePending(ctx context.Context, pair Pair) error {
	if pair.ID == "" || pair.AccountID == "" || pair.SourceMachineID == "" ||
		pair.TargetMachineID == "" || pair.TargetFingerprint == "" ||
		pair.SourceEncryptionKey == "" || pair.SourceSignature == "" ||
		len(pair.LocalPrivateKey) != 32 || !time.Now().Before(pair.ExpiresAt) ||
		pair.TargetSignature != "" {
		return errors.New("peer_pending_invalid")
	}
	return s.insert(ctx, "peer_pairs", PairLimit, pair.ID, "", pair)
}

// PinPair stores an already authenticated transcript and never overwrites an
// existing pair ID. Re-pairing creates a new ID and key.
func (s *Store) PinPair(ctx context.Context, pair Pair, localMachineID, comparedPeerFingerprint string) error {
	if pair.ID == "" || len(pair.LocalPrivateKey) != 32 || pair.AccountID == "" ||
		pair.SourcePublicKey == "" || pair.TargetPublicKey == "" ||
		pair.SourceSignature == "" || pair.TargetSignature == "" ||
		!time.Now().Before(pair.ExpiresAt) || !pair.RevokedAt.IsZero() {
		return errors.New("peer_pair_invalid")
	}
	transcript := agenthandoff.PairTranscript{
		PairID: pair.ID, SourceMachineID: pair.SourceMachineID,
		TargetMachineID: pair.TargetMachineID,
		SourcePublicKey: pair.SourcePublicKey, TargetPublicKey: pair.TargetPublicKey,
		SourceFingerprint: pair.SourceFingerprint, TargetFingerprint: pair.TargetFingerprint,
		SourceEncryptionKey: pair.SourceEncryptionKey, TargetEncryptionKey: pair.TargetEncryptionKey,
		SourceOfferSignature: pair.SourceSignature, TargetAcceptSignature: pair.TargetSignature,
	}
	if err := agenthandoff.VerifyTranscript(transcript, localMachineID, comparedPeerFingerprint); err != nil {
		return err
	}
	private, err := ecdh.X25519().NewPrivateKey(pair.LocalPrivateKey)
	if err != nil {
		return err
	}
	keys := agenthandoff.PairKeys{
		PairID: pair.ID, SourceMachineID: pair.SourceMachineID, TargetMachineID: pair.TargetMachineID,
		SourceEncryptionKey: pair.SourceEncryptionKey, TargetEncryptionKey: pair.TargetEncryptionKey,
	}
	if _, _, err := agenthandoff.PairKey(keys, private, localMachineID == pair.SourceMachineID); err != nil {
		return err
	}
	prior, err := s.Pair(ctx, pair.ID)
	if err == nil {
		if prior.TargetSignature != "" {
			old, _ := json.Marshal(prior)
			current, _ := json.Marshal(pair)
			if string(old) == string(current) {
				return nil
			}
			return errors.New("peer_pair_mismatch")
		}
		if prior.AccountID != pair.AccountID ||
			prior.SourceMachineID != pair.SourceMachineID ||
			prior.TargetMachineID != pair.TargetMachineID ||
			prior.TargetFingerprint != pair.TargetFingerprint ||
			prior.SourceEncryptionKey != pair.SourceEncryptionKey ||
			prior.SourceSignature != pair.SourceSignature ||
			string(prior.LocalPrivateKey) != string(pair.LocalPrivateKey) {
			return errors.New("peer_pending_mismatch")
		}
		return s.replace(ctx, "peer_pairs", pair.ID, pair)
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	return s.insert(ctx, "peer_pairs", PairLimit, pair.ID, "", pair)
}

func (s *Store) Pair(ctx context.Context, id string) (Pair, error) {
	var pair Pair
	err := s.db.QueryRowContext(ctx, "SELECT body FROM peer_pairs WHERE id=?", id).Scan(&pairBody{into: &pair})
	if errors.Is(err, sql.ErrNoRows) {
		return Pair{}, ErrNotFound
	}
	return pair, err
}

// ListPairs reads the bounded durable table, including pending and revoked
// rows. The caller decides which rows are currently displayable. An oversized
// or unreadable table is an error, not an apparently empty authority list.
func (s *Store) ListPairs(ctx context.Context) ([]Pair, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,body FROM peer_pairs ORDER BY rowid DESC LIMIT ?", PairLimit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pairs := make([]Pair, 0)
	for rows.Next() {
		var id string
		var pair Pair
		if err := rows.Scan(&id, &pairBody{into: &pair}); err != nil {
			return nil, err
		}
		pairs = append(pairs, pair)
		if len(pairs) > PairLimit {
			return nil, ErrFull
		}
		if pair.ID == "" || pair.ID != id {
			return nil, errors.New("peer_record_unreadable")
		}
	}
	return pairs, rows.Err()
}

func (s *Store) PinGrant(ctx context.Context, grant Grant) error {
	if grant.ID == "" || grant.PairID == "" || grant.Source.MachineID == "" ||
		grant.Source.SessionID == "" || grant.Source.ExecutionGeneration == "" ||
		grant.Target.MachineID == "" || grant.Target.SessionID == "" ||
		grant.Target.ExecutionGeneration == "" || !time.Now().Before(grant.ExpiresAt) ||
		(!grant.AllowMessage && !grant.AllowHandoff) {
		return errors.New("peer_grant_invalid")
	}
	pair, err := s.Pair(ctx, grant.PairID)
	if err != nil {
		return err
	}
	if pair.TargetSignature == "" || !pair.RevokedAt.IsZero() ||
		!time.Now().Before(pair.ExpiresAt) ||
		grant.ExpiresAt.After(pair.ExpiresAt) ||
		grant.Source.MachineID != pair.SourceMachineID ||
		grant.Target.MachineID != pair.TargetMachineID ||
		grant.SourceKeyFingerprint != pair.SourceFingerprint {
		return errors.New("peer_grant_pair_mismatch")
	}
	prior, err := s.Grant(ctx, grant.ID)
	if err == nil {
		old, _ := json.Marshal(prior)
		newValue, _ := json.Marshal(grant)
		if string(old) == string(newValue) {
			return nil
		}
		return errors.New("peer_grant_mismatch")
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	return s.insert(ctx, "peer_grants", GrantLimit, grant.ID, grant.PairID, grant)
}

func (s *Store) Grant(ctx context.Context, id string) (Grant, error) {
	var grant Grant
	err := s.db.QueryRowContext(ctx, "SELECT body FROM peer_grants WHERE id=?", id).Scan(&pairBody{into: &grant})
	if errors.Is(err, sql.ErrNoRows) {
		return Grant{}, ErrNotFound
	}
	return grant, err
}

// ListGrants has the same complete-or-error bound as ListPairs. It does not
// put request bodies, encryption material or receipt contents on the wire.
func (s *Store) ListGrants(ctx context.Context) ([]Grant, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,pair_id,body FROM peer_grants ORDER BY rowid DESC LIMIT ?", GrantLimit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	grants := make([]Grant, 0)
	for rows.Next() {
		var id, pairID string
		var grant Grant
		if err := rows.Scan(&id, &pairID, &pairBody{into: &grant}); err != nil {
			return nil, err
		}
		grants = append(grants, grant)
		if len(grants) > GrantLimit {
			return nil, ErrFull
		}
		if grant.ID == "" || grant.ID != id || grant.PairID == "" || grant.PairID != pairID {
			return nil, errors.New("peer_record_unreadable")
		}
	}
	return grants, rows.Err()
}

// PutInbox is idempotent only for byte-identical request and content. The
// caller has already claimed the request receipt and rechecked admission.
func (s *Store) PutInbox(ctx context.Context, item InboxItem) error {
	if item.Request.RequestID == "" || item.Request.Target.SessionID == "" ||
		item.Body == "" || item.At.IsZero() {
		return errors.New("peer_inbox_invalid")
	}
	prior, err := s.Inbox(ctx, item.Request.RequestID)
	if err == nil {
		if prior.Request == item.Request && prior.Body == item.Body {
			return nil
		}
		return errors.New("peer_inbox_request_conflict")
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	encoded, err := json.Marshal(item)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureCapacityTx(ctx, tx, inboxCountSQL, InboxLimit); err != nil {
		return err
	}
	if ok, err := checkInboxTombstone(ctx, tx, item); err != nil || ok {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO peer_inbox(id,target_session,body) VALUES(?,?,?)",
		item.Request.RequestID, item.Request.Target.SessionID, encoded); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Inbox(ctx context.Context, id string) (InboxItem, error) {
	var item InboxItem
	err := s.db.QueryRowContext(ctx, "SELECT body FROM peer_inbox WHERE id=?", id).Scan(&pairBody{into: &item})
	if errors.Is(err, sql.ErrNoRows) {
		return InboxItem{}, ErrNotFound
	}
	return item, err
}

// InboxPage returns one exact execution's newest work before an optional
// request ID. The caller receives a cursor only when another matching item
// exists, so no Cloud reply grows with the durable inbox's total size.
func (s *Store) InboxPage(ctx context.Context, target agenthandoff.Endpoint, beforeID string) ([]InboxItem, string, error) {
	before := int64(1<<63 - 1)
	if beforeID != "" {
		var cursor InboxItem
		if err := s.db.QueryRowContext(ctx, "SELECT rowid,body FROM peer_inbox WHERE id=?", beforeID).
			Scan(&before, &pairBody{into: &cursor}); errors.Is(err, sql.ErrNoRows) {
			return nil, "", ErrNotFound
		} else if err != nil {
			return nil, "", err
		} else if cursor.Request.Target != target {
			return nil, "", ErrNotFound
		}
	}
	rows, err := s.db.QueryContext(ctx, "SELECT body FROM peer_inbox WHERE target_session=? AND rowid<? ORDER BY rowid DESC LIMIT ?",
		target.SessionID, before, InboxLimit)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	items := make([]InboxItem, 0, InboxPageLimit)
	for rows.Next() {
		var item InboxItem
		if err := rows.Scan(&pairBody{into: &item}); err != nil {
			return nil, "", err
		}
		if item.Request.Target != target {
			continue
		}
		if len(items) == InboxPageLimit {
			rows.Close()
			s.markInboxPageRead(ctx, items)
			return items, items[len(items)-1].Request.RequestID, nil
		}
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err == nil {
		s.markInboxPageRead(ctx, items)
	}
	return items, "", err
}

func (s *Store) SaveOutbox(ctx context.Context, item OutboxItem) error {
	if item.Request.RequestID == "" || item.At.IsZero() ||
		item.RelayAccepted != "unknown" || item.RelayDelivered != "unknown" {
		return errors.New("peer_outbox_invalid")
	}
	prior, err := s.Outbox(ctx, item.Request.RequestID)
	if err == nil {
		if prior.Request == item.Request {
			return nil
		}
		return errors.New("peer_outbox_request_conflict")
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	return s.saveOutboxTx(ctx, item)
}

func (s *Store) Outbox(ctx context.Context, id string) (OutboxItem, error) {
	var item OutboxItem
	err := s.db.QueryRowContext(ctx, "SELECT body FROM peer_outbox WHERE id=?", id).Scan(&pairBody{into: &item})
	if errors.Is(err, sql.ErrNoRows) {
		return OutboxItem{}, ErrNotFound
	}
	return item, err
}

// MarkOutbox applies only evidence the relay returned for a saved request.
// Conflicting relay answers fall back to unknown rather than choosing one.
func (s *Store) MarkOutbox(ctx context.Context, id, accepted, delivered string) error {
	item, err := s.Outbox(ctx, id)
	if err != nil {
		return err
	}
	if accepted != "" {
		if accepted != "accepted" {
			return errors.New("peer_outbox_status_invalid")
		}
		item.RelayAccepted = "accepted"
	}
	if delivered != "" {
		switch delivered {
		case "delivered", "machine_offline", "unknown":
		default:
			return errors.New("peer_outbox_status_invalid")
		}
		if item.RelayConflict || item.RelayDelivered != "unknown" && item.RelayDelivered != delivered {
			item.RelayDelivered = "unknown"
			item.RelayConflict = true
		} else {
			item.RelayDelivered = delivered
		}
	}
	return s.replace(ctx, "peer_outbox", id, item)
}

func (s *Store) SaveTaskStartOutbox(ctx context.Context, item TaskStartOutboxItem) error {
	if item.Start.TaskID == "" || item.Start.RequestID == "" || item.At.IsZero() ||
		item.RelayAccepted != "unknown" || item.RelayDelivered != "unknown" {
		return errors.New("peer_task_start_outbox_invalid")
	}
	prior, err := s.TaskStartOutbox(ctx, item.Start.TaskID)
	if err == nil {
		if prior.Start == item.Start && string(prior.Frame) == string(item.Frame) {
			return nil
		}
		return errors.New("peer_task_start_outbox_conflict")
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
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
	if ok, err := checkTaskStartTombstone(ctx, tx, item); err != nil || ok {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO peer_task_starts(id,request_id,body) VALUES(?,?,?)",
		item.Start.TaskID, item.Start.RequestID, encoded); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) TaskStartOutbox(ctx context.Context, id string) (TaskStartOutboxItem, error) {
	var item TaskStartOutboxItem
	err := s.db.QueryRowContext(ctx, "SELECT body FROM peer_task_starts WHERE id=?", id).
		Scan(&pairBody{into: &item})
	if errors.Is(err, sql.ErrNoRows) {
		return TaskStartOutboxItem{}, ErrNotFound
	}
	return item, err
}

func (s *Store) TaskStartOutboxByRequest(ctx context.Context, requestID string) (TaskStartOutboxItem, error) {
	var item TaskStartOutboxItem
	err := s.db.QueryRowContext(ctx, "SELECT body FROM peer_task_starts WHERE request_id=?", requestID).
		Scan(&pairBody{into: &item})
	if errors.Is(err, sql.ErrNoRows) {
		return TaskStartOutboxItem{}, ErrNotFound
	}
	return item, err
}

func (s *Store) MarkTaskStartOutbox(ctx context.Context, id, delivered string) error {
	item, err := s.TaskStartOutbox(ctx, id)
	if err != nil {
		return err
	}
	switch delivered {
	case "delivered", "machine_offline", "unknown":
	default:
		return errors.New("peer_task_start_outbox_status_invalid")
	}
	item.RelayAccepted = "accepted"
	// A later successful retry establishes that at least one socket delivery
	// occurred. A later offline attempt cannot erase that earlier evidence.
	if delivered == "delivered" || item.RelayDelivered != "delivered" {
		item.RelayDelivered = delivered
	}
	return s.replace(ctx, "peer_task_starts", id, item)
}

// MarkTaskStartOpened pins the first target execution. A conflicting opened
// event cannot switch this task to another Session or process generation.
func (s *Store) MarkTaskStartOpened(ctx context.Context, id, sessionID, generation string) error {
	if sessionID == "" || generation == "" {
		return errors.New("peer_remote_execution_invalid")
	}
	item, err := s.TaskStartOutbox(ctx, id)
	if err != nil {
		return err
	}
	if item.TargetSessionID != "" || item.TargetGeneration != "" {
		if item.TargetSessionID == sessionID && item.TargetGeneration == generation {
			return nil
		}
		return errors.New("peer_remote_execution_changed")
	}
	item.TargetSessionID, item.TargetGeneration = sessionID, generation
	return s.replace(ctx, "peer_task_starts", id, item)
}

// SaveRemoteTask claims a target task before any Session is opened. It shares
// the inbox capacity and refuses a request ID reused for another task.
func (s *Store) SaveRemoteTask(ctx context.Context, task RemoteTask) error {
	if task.Start.TaskID == "" || task.Start.RequestID == "" || task.At.IsZero() ||
		task.State != "accepted" || task.TargetSessionID != "" || task.TargetGeneration != "" ||
		task.Result != "" || agenthandoff.ValidateTaskStart(task.Start, []byte(task.Body)) != nil {
		return errors.New("peer_remote_task_invalid")
	}
	prior, err := s.RemoteTask(ctx, task.Start.TaskID)
	if err == nil {
		if prior.Start == task.Start && prior.Body == task.Body {
			return nil
		}
		return errors.New("peer_remote_task_conflict")
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	encoded, err := json.Marshal(task)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureCapacityTx(ctx, tx, inboxCountSQL, InboxLimit); err != nil {
		return err
	}
	if ok, err := checkRemoteTaskTombstone(ctx, tx, task); err != nil || ok {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO peer_remote_tasks(id,request_id,body) VALUES(?,?,?)",
		task.Start.TaskID, task.Start.RequestID, encoded); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) RemoteTask(ctx context.Context, id string) (RemoteTask, error) {
	var task RemoteTask
	err := s.db.QueryRowContext(ctx, "SELECT body FROM peer_remote_tasks WHERE id=?", id).
		Scan(&pairBody{into: &task})
	if errors.Is(err, sql.ErrNoRows) {
		return RemoteTask{}, ErrNotFound
	}
	return task, err
}

// MarkRemoteTaskOpened records the exact target execution. A second opening
// cannot overwrite it, even when its Session ID happens to be the same.
func (s *Store) MarkRemoteTaskOpened(ctx context.Context, id, sessionID, generation string) error {
	if sessionID == "" || generation == "" {
		return errors.New("peer_remote_execution_invalid")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw []byte
	err = tx.QueryRowContext(ctx, "SELECT body FROM peer_remote_tasks WHERE id=?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var task RemoteTask
	if err := json.Unmarshal(raw, &task); err != nil {
		return err
	}
	if task.State == "opened" && task.TargetSessionID == sessionID && task.TargetGeneration == generation {
		return nil
	}
	if task.State != "accepted" {
		return errors.New("peer_remote_task_already_opened")
	}
	task.State, task.TargetSessionID, task.TargetGeneration = "opened", sessionID, generation
	encoded, err := json.Marshal(task)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE peer_remote_tasks SET body=? WHERE id=?", encoded, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) MarkRemoteTaskFinished(ctx context.Context, id, result string) error {
	if result == "" || len(result) > agenthandoff.MaxBodyBytes {
		return errors.New("peer_remote_result_invalid")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw []byte
	if err := tx.QueryRowContext(ctx, "SELECT body FROM peer_remote_tasks WHERE id=?", id).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var task RemoteTask
	if err := json.Unmarshal(raw, &task); err != nil {
		return err
	}
	if task.State == "finished" && task.Result == result {
		return nil
	}
	if task.State != "opened" || task.Result != "" {
		return errors.New("peer_remote_task_not_opened")
	}
	task.State, task.Result = "finished", result
	encoded, err := json.Marshal(task)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE peer_remote_tasks SET body=? WHERE id=?", encoded, id); err != nil {
		return err
	}
	return tx.Commit()
}

func taskEventKey(event agenthandoff.TaskEvent) string {
	return event.Start.TaskID + "/" + event.Sender.MachineID + "/" + event.RequestID
}

func (s *Store) SaveTaskEvent(ctx context.Context, record TaskEventRecord) error {
	if record.At.IsZero() || (record.Direction != "in" && record.Direction != "out") ||
		agenthandoff.ValidateTaskEventHeader(record.Event) != nil ||
		agenthandoff.ValidateTaskEvent(record.Event, []byte(record.Body)) != nil && record.Direction == "in" ||
		(record.Direction == "in" && (len(record.Frame) != 0 || record.RelayDelivered != "")) ||
		(record.Direction == "out" && (len(record.Frame) == 0 || record.Body != "" ||
			record.RelayDelivered != "unknown")) {
		return errors.New("peer_task_event_invalid")
	}
	key := taskEventKey(record.Event)
	prior, err := s.TaskEvent(ctx, record.Event)
	if err == nil {
		if prior.Event == record.Event && prior.Direction == record.Direction &&
			prior.Body == record.Body && string(prior.Frame) == string(record.Frame) {
			return nil
		}
		return errors.New("peer_task_event_conflict")
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query, limit := inboxCountSQL, InboxLimit
	if record.Direction == "out" {
		query, limit = outboxCountSQL, OutboxLimit
	}
	if err := ensureCapacityTx(ctx, tx, query, limit); err != nil {
		return err
	}
	if ok, err := checkTaskEventTombstone(ctx, tx, record); err != nil || ok {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO peer_task_events(id,task_id,request_id,direction,kind,body) VALUES(?,?,?,?,?,?)",
		key, record.Event.Start.TaskID, record.Event.RequestID, record.Direction, record.Event.Kind, encoded); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) TaskEvent(ctx context.Context, event agenthandoff.TaskEvent) (TaskEventRecord, error) {
	var record TaskEventRecord
	err := s.db.QueryRowContext(ctx, "SELECT body FROM peer_task_events WHERE id=?", taskEventKey(event)).
		Scan(&pairBody{into: &record})
	if errors.Is(err, sql.ErrNoRows) {
		return TaskEventRecord{}, ErrNotFound
	}
	return record, err
}

func (s *Store) TaskEventByRequest(ctx context.Context, requestID string) (TaskEventRecord, error) {
	var record TaskEventRecord
	err := s.db.QueryRowContext(ctx, "SELECT body FROM peer_task_events WHERE request_id=?", requestID).
		Scan(&pairBody{into: &record})
	if errors.Is(err, sql.ErrNoRows) {
		return TaskEventRecord{}, ErrNotFound
	}
	return record, err
}

func (s *Store) TaskEvents(ctx context.Context, taskID string) ([]TaskEventRecord, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT body FROM peer_task_events WHERE task_id=? ORDER BY rowid", taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []TaskEventRecord
	for rows.Next() {
		var record TaskEventRecord
		if err := rows.Scan(&pairBody{into: &record}); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

func (s *Store) PendingTaskFinishes(ctx context.Context) ([]TaskEventRecord, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT body FROM peer_task_events WHERE direction='in' ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []TaskEventRecord
	for rows.Next() {
		var record TaskEventRecord
		if err := rows.Scan(&pairBody{into: &record}); err != nil {
			return nil, err
		}
		if record.Event.Kind == agenthandoff.TaskEventFinish && !record.NoticeDelivered &&
			record.ObservedAt.IsZero() {
			records = append(records, record)
		}
	}
	return records, rows.Err()
}

func (s *Store) MarkTaskFinishNotified(ctx context.Context, event agenthandoff.TaskEvent) error {
	return s.updateTaskFinish(ctx, event, func(record *TaskEventRecord) error {
		record.NoticeDelivered = true
		return nil
	})
}

func (s *Store) MarkTaskFinishObserved(ctx context.Context, event agenthandoff.TaskEvent) error {
	return s.updateTaskFinish(ctx, event, func(record *TaskEventRecord) error {
		if record.ObservedAt.IsZero() {
			record.ObservedAt = time.Now().UTC()
		}
		return nil
	})
}

func (s *Store) MarkTaskFinishAcknowledged(ctx context.Context, event agenthandoff.TaskEvent) error {
	return s.updateTaskFinish(ctx, event, func(record *TaskEventRecord) error {
		if record.ObservedAt.IsZero() {
			return errors.New("peer_task_finish_unobserved")
		}
		if record.AcknowledgedAt.IsZero() {
			record.AcknowledgedAt = time.Now().UTC()
		}
		return nil
	})
}

// Compare the original blob when advancing independent notice and Agent-read
// rungs, so concurrent updates cannot silently erase each other.
func (s *Store) updateTaskFinish(ctx context.Context, event agenthandoff.TaskEvent,
	change func(*TaskEventRecord) error) error {
	key := taskEventKey(event)
	for attempt := 0; attempt < 8; attempt++ {
		var original []byte
		if err := s.db.QueryRowContext(ctx, "SELECT body FROM peer_task_events WHERE id=?", key).Scan(&original); err != nil {
			return errors.New("peer_task_finish_missing")
		}
		var record TaskEventRecord
		if json.Unmarshal(original, &record) != nil || record.Direction != "in" ||
			record.Event != event || record.Event.Kind != agenthandoff.TaskEventFinish {
			return errors.New("peer_task_finish_missing")
		}
		if err := change(&record); err != nil {
			return err
		}
		updated, err := json.Marshal(record)
		if err != nil {
			return err
		}
		result, err := s.db.ExecContext(ctx, "UPDATE peer_task_events SET body=? WHERE id=? AND body=?", updated, key, original)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err == nil && n == 1 {
			return nil
		}
	}
	return errors.New("peer_task_finish_update_conflict")
}

func (s *Store) MarkTaskEventDelivered(ctx context.Context, event agenthandoff.TaskEvent,
	status string) error {
	if status != "delivered" && status != "machine_offline" && status != "unknown" {
		return errors.New("peer_task_event_status_invalid")
	}
	record, err := s.TaskEvent(ctx, event)
	if err != nil || record.Direction != "out" {
		return errors.New("peer_task_event_outbox_missing")
	}
	if status == "delivered" || record.RelayDelivered != "delivered" {
		record.RelayDelivered = status
	}
	return s.replace(ctx, "peer_task_events", taskEventKey(event), record)
}

func (s *Store) insert(ctx context.Context, table string, limit int, id, pairID string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if table == "peer_outbox" {
		if err := ensureCapacityTx(ctx, tx, outboxCountSQL, limit); err != nil {
			return err
		}
	} else {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&count); err != nil {
			return err
		}
		if count >= limit {
			return ErrFull
		}
	}
	query := "INSERT INTO peer_pairs(id,body) VALUES(?,?)"
	args := []any{id, encoded}
	if table == "peer_grants" {
		query = "INSERT INTO peer_grants(id,pair_id,body) VALUES(?,?,?)"
		args = []any{id, pairID, encoded}
	} else if table == "peer_outbox" {
		query = "INSERT INTO peer_outbox(id,body) VALUES(?,?)"
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return err
	}
	return tx.Commit()
}

// RevokePair and RevokeGrant persist a local denial before the Cloud DELETE.
// A failed Cloud call therefore cannot leave this machine accepting work.
func (s *Store) RevokePair(ctx context.Context, id string, at time.Time) error {
	if at.IsZero() {
		at = time.Now()
	}
	pair, err := s.Pair(ctx, id)
	if err != nil {
		return err
	}
	pair.RevokedAt = at
	return s.replace(ctx, "peer_pairs", id, pair)
}

func (s *Store) RevokeGrant(ctx context.Context, id string, at time.Time) error {
	if at.IsZero() {
		at = time.Now()
	}
	grant, err := s.Grant(ctx, id)
	if err != nil {
		return err
	}
	grant.RevokedAt = at
	return s.replace(ctx, "peer_grants", id, grant)
}

func (s *Store) replace(ctx context.Context, table, id string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, "UPDATE "+table+" SET body=? WHERE id=?", encoded, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNotFound
	}
	return nil
}

type pairBody struct{ into any }

func (p *pairBody) Scan(src any) error {
	data, ok := src.([]byte)
	if !ok {
		return fmt.Errorf("peer_record_unreadable")
	}
	if err := json.Unmarshal(data, p.into); err != nil {
		return fmt.Errorf("peer_record_unreadable: %w", err)
	}
	return nil
}

// PendingTaskMessages is the durable wake outbox for received task messages.
func (s *Store) PendingTaskMessages(ctx context.Context) ([]TaskEventRecord, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT body FROM peer_task_events WHERE direction='in' AND kind='message' ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []TaskEventRecord
	for rows.Next() {
		var record TaskEventRecord
		if err := rows.Scan(&pairBody{into: &record}); err != nil {
			return nil, err
		}
		if !record.NoticeDelivered {
			records = append(records, record)
		}
	}
	return records, rows.Err()
}
func (s *Store) MarkTaskMessageNotified(ctx context.Context, event agenthandoff.TaskEvent) error {
	var original []byte
	key := taskEventKey(event)
	if err := s.db.QueryRowContext(ctx, "SELECT body FROM peer_task_events WHERE id=?", key).Scan(&original); err != nil {
		return err
	}
	var record TaskEventRecord
	if json.Unmarshal(original, &record) != nil || record.Direction != "in" || record.Event != event || event.Kind != agenthandoff.TaskEventMessage {
		return errors.New("peer_task_message_missing")
	}
	record.NoticeDelivered = true
	updated, err := json.Marshal(record)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, "UPDATE peer_task_events SET body=? WHERE id=? AND body=?", updated, key, original)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("peer_task_message_changed")
	}
	return nil
}
