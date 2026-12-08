package workstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/domain/workflow"
)

// s.policy.WorkflowSnapshotBytes bounds one complete immutable launch snapshot.
var (
	ErrWorkflowSnapshotTooLarge  = errors.New("workflow_snapshot_too_large")
	ErrWorkflowLaunchUnknown     = errors.New("workflow_launch_unknown")
	ErrWorkflowLaunchConflict    = errors.New("workflow_launch_conflict")
	ErrWorkflowConversationTaken = errors.New("workflow_conversation_taken")
)

const workflowSchema = `
CREATE TABLE IF NOT EXISTS workflow_snapshots (
 id TEXT PRIMARY KEY, document BLOB NOT NULL, created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS workflow_launches (
 id TEXT PRIMARY KEY,
 snapshot_id TEXT NOT NULL REFERENCES workflow_snapshots(id),
 terminal_id TEXT NOT NULL DEFAULT '',
 conversation_id TEXT NOT NULL DEFAULT '',
 state TEXT NOT NULL CHECK(state IN ('pending','bound','failed')),
 created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS workflow_conversations (
 conversation_id TEXT PRIMARY KEY,
 snapshot_id TEXT NOT NULL REFERENCES workflow_snapshots(id)
);
`

// WorkflowLaunch is a durable intent. A failed intent cannot later bind, and a
// bound intent cannot change its terminal, conversation, or snapshot.
type WorkflowLaunch struct {
	ID             string            `json:"id"`
	SnapshotID     string            `json:"snapshot_id"`
	Snapshot       workflow.Snapshot `json:"snapshot"`
	TerminalID     string            `json:"terminal_id"`
	ConversationID string            `json:"conversation_id"`
	State          string            `json:"state"`
	CreatedAt      int64             `json:"created_at"`
}

// PrepareWorkflowLaunch atomically stores an immutable snapshot and a unique
// pending intent before a process is launched. Snapshot identity is its digest.
func (s *WorkflowStore) PrepareWorkflowLaunch(ctx context.Context, snapshot workflow.Snapshot) (WorkflowLaunch, error) {
	if err := snapshot.Validate(); err != nil {
		return WorkflowLaunch{}, err
	}
	snapshot, err := workflow.Seal(snapshot)
	if err != nil {
		return WorkflowLaunch{}, err
	}
	document, err := json.Marshal(snapshot)
	if err != nil {
		return WorkflowLaunch{}, err
	}
	if len(document) > s.policy.WorkflowSnapshotBytes {
		return WorkflowLaunch{}, ErrWorkflowSnapshotTooLarge
	}
	id, err := squadstore.RandomLaunchValue(16)
	if err != nil {
		return WorkflowLaunch{}, err
	}
	now := time.Now().Unix()
	err = s.base.Write(ctx, func(tx *sql.Tx) (int64, error) {
		res, err := tx.ExecContext(ctx, `INSERT INTO workflow_snapshots(id,document,created_at) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING`, snapshot.Digest, document, now)
		if err != nil {
			return 0, err
		}
		inserted, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		var existing []byte
		if err := tx.QueryRowContext(ctx, `SELECT substr(document,1,?) FROM workflow_snapshots WHERE id=?`, s.policy.WorkflowSnapshotBytes+1, snapshot.Digest).Scan(&existing); err != nil {
			return 0, err
		}
		if !bytes.Equal(document, existing) {
			return 0, workflow.ErrDigestMismatch
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO workflow_launches(id,snapshot_id,state,created_at) VALUES(?,?,'pending',?)`, id, snapshot.Digest, now)
		return inserted + 1, err
	})
	if err != nil {
		return WorkflowLaunch{}, err
	}
	// Decode the persisted document so returned slices never alias caller data.
	var independent workflow.Snapshot
	if err := json.Unmarshal(document, &independent); err != nil {
		return WorkflowLaunch{}, err
	}
	return WorkflowLaunch{ID: id, SnapshotID: snapshot.Digest, Snapshot: independent, State: "pending", CreatedAt: now}, nil
}

// RecordWorkflowTerminal records the first terminal and accepts identical retries.
func (s *WorkflowStore) RecordWorkflowTerminal(ctx context.Context, launchID, terminalID string) error {
	if launchID == "" || terminalID == "" {
		return ErrWorkflowLaunchConflict
	}
	return s.base.Write(ctx, func(tx *sql.Tx) (int64, error) {
		var existing, state string
		err := tx.QueryRowContext(ctx, `SELECT terminal_id,state FROM workflow_launches WHERE id=?`, launchID).Scan(&existing, &state)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrWorkflowLaunchUnknown
		}
		if err != nil {
			return 0, err
		}
		if state == "failed" || (existing != "" && existing != terminalID) {
			return 0, ErrWorkflowLaunchConflict
		}
		if existing == terminalID {
			return 0, nil
		}
		if state != "pending" {
			return 0, ErrWorkflowLaunchConflict
		}
		_, err = tx.ExecContext(ctx, `UPDATE workflow_launches SET terminal_id=? WHERE id=?`, terminalID, launchID)
		return 1, err
	})
}

// BindWorkflowConversation requires the launch's recorded terminal. A provider
// conversation retains its original snapshot; resumes may bind a new terminal
// only when their snapshot matches that immutable original.
func (s *WorkflowStore) BindWorkflowConversation(ctx context.Context, launchID, terminalID, conversationID string) error {
	if launchID == "" || terminalID == "" || conversationID == "" {
		return ErrWorkflowLaunchConflict
	}
	return s.base.Write(ctx, func(tx *sql.Tx) (int64, error) {
		var terminal, conversation, state, snapshotID string
		err := tx.QueryRowContext(ctx, `SELECT terminal_id,conversation_id,state,snapshot_id FROM workflow_launches WHERE id=?`, launchID).Scan(&terminal, &conversation, &state, &snapshotID)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrWorkflowLaunchUnknown
		}
		if err != nil {
			return 0, err
		}
		if terminal != terminalID || state == "failed" {
			return 0, ErrWorkflowLaunchConflict
		}
		if state == "bound" && conversation == conversationID {
			return 0, nil
		}
		if state != "pending" || conversation != "" {
			return 0, ErrWorkflowLaunchConflict
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO workflow_conversations(conversation_id,snapshot_id) VALUES(?,?) ON CONFLICT(conversation_id) DO NOTHING`, conversationID, snapshotID)
		if err != nil {
			return 0, err
		}
		inserted, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		var originalSnapshot string
		if err := tx.QueryRowContext(ctx, `SELECT snapshot_id FROM workflow_conversations WHERE conversation_id=?`, conversationID).Scan(&originalSnapshot); err != nil {
			return 0, err
		}
		if originalSnapshot != snapshotID {
			return 0, ErrWorkflowConversationTaken
		}
		_, err = tx.ExecContext(ctx, `UPDATE workflow_launches SET conversation_id=?,state='bound' WHERE id=?`, conversationID, launchID)
		return inserted + 1, err
	})
}

// FailWorkflowLaunch preserves the intent for diagnosis; it cannot invalidate
// an already-bound conversation. Repeating a failure is idempotent.
func (s *WorkflowStore) FailWorkflowLaunch(ctx context.Context, launchID string) error {
	if launchID == "" {
		return ErrWorkflowLaunchUnknown
	}
	return s.base.Write(ctx, func(tx *sql.Tx) (int64, error) {
		var state string
		err := tx.QueryRowContext(ctx, `SELECT state FROM workflow_launches WHERE id=?`, launchID).Scan(&state)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrWorkflowLaunchUnknown
		}
		if err != nil {
			return 0, err
		}
		if state == "bound" {
			return 0, ErrWorkflowLaunchConflict
		}
		if state == "failed" {
			return 0, nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE workflow_launches SET state='failed' WHERE id=?`, launchID)
		return 1, err
	})
}

// WorkflowSnapshotForConversation reads the original binding, including after a
// restart or settings edit. An older conversation has no inferred snapshot.
func (s *WorkflowStore) WorkflowSnapshotForConversation(ctx context.Context, conversationID string) (workflow.Snapshot, bool, error) {
	if conversationID == "" {
		return workflow.Snapshot{}, false, nil
	}
	if err := reading(); err != nil {
		return workflow.Snapshot{}, false, err
	}
	var document []byte
	var snapshotID string
	err := s.base.Reader().QueryRowContext(ctx, `SELECT s.id,substr(s.document,1,?) FROM workflow_snapshots s JOIN workflow_conversations c ON s.id=c.snapshot_id WHERE c.conversation_id=?`, s.policy.WorkflowSnapshotBytes+1, conversationID).Scan(&snapshotID, &document)
	if errors.Is(err, sql.ErrNoRows) {
		return workflow.Snapshot{}, false, nil
	}
	if err != nil {
		return workflow.Snapshot{}, false, classify(err)
	}
	snapshot, err := s.decodeWorkflowSnapshot(document, snapshotID)
	return snapshot, err == nil, err
}

// WorkflowLaunchByID returns one bounded snapshot, never a historical scan.
func (s *WorkflowStore) WorkflowLaunchByID(ctx context.Context, id string) (WorkflowLaunch, bool, error) {
	if id == "" {
		return WorkflowLaunch{}, false, nil
	}
	if err := reading(); err != nil {
		return WorkflowLaunch{}, false, err
	}
	var l WorkflowLaunch
	var document []byte
	err := s.base.Reader().QueryRowContext(ctx, `SELECT l.id,l.snapshot_id,l.terminal_id,l.conversation_id,l.state,l.created_at,substr(s.document,1,?) FROM workflow_launches l JOIN workflow_snapshots s ON l.snapshot_id=s.id WHERE l.id=?`, s.policy.WorkflowSnapshotBytes+1, id).Scan(&l.ID, &l.SnapshotID, &l.TerminalID, &l.ConversationID, &l.State, &l.CreatedAt, &document)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkflowLaunch{}, false, nil
	}
	if err != nil {
		return WorkflowLaunch{}, false, classify(err)
	}
	l.Snapshot, err = s.decodeWorkflowSnapshot(document, l.SnapshotID)
	return l, err == nil, err
}

func (s *WorkflowStore) decodeWorkflowSnapshot(document []byte, snapshotID string) (workflow.Snapshot, error) {
	if len(document) > s.policy.WorkflowSnapshotBytes {
		return workflow.Snapshot{}, ErrWorkflowSnapshotTooLarge
	}
	if !json.Valid(document) {
		return workflow.Snapshot{}, workflow.ErrInvalidSnapshot
	}
	var snapshot workflow.Snapshot
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return workflow.Snapshot{}, err
	}
	if err := snapshot.Validate(); err != nil {
		return workflow.Snapshot{}, err
	}
	if snapshot.Digest != snapshotID {
		return workflow.Snapshot{}, workflow.ErrDigestMismatch
	}
	return snapshot, nil
}

// WorkflowCounts is actual retained storage usage, not a launch estimate.
type WorkflowCounts struct {
	Launches             int64
	LargestSnapshotBytes int64
}

// WorkflowUsage reads both diagnostics from one consistent SQLite statement.
func (s *WorkflowStore) WorkflowUsage(ctx context.Context) (WorkflowCounts, error) {
	if err := reading(); err != nil {
		return WorkflowCounts{}, err
	}
	var counts WorkflowCounts
	err := s.base.Reader().QueryRowContext(ctx, `SELECT (SELECT count(*) FROM workflow_launches), (SELECT coalesce(max(length(CAST(document AS BLOB))),0) FROM workflow_snapshots)`).Scan(&counts.Launches, &counts.LargestSnapshotBytes)
	return counts, classify(err)
}

// PruneFailedWorkflows deletes a bounded batch of failed workflow launches
// and unreferenced snapshots older than the retention cutoff. Pending/bound launches and bound
// workflow_conversations are never deleted.
func (s *WorkflowStore) PruneFailedWorkflows(ctx context.Context, now time.Time, retentionSeconds, batchSize int) (int64, int64, error) {
	cutoff := now.Add(-time.Duration(retentionSeconds) * time.Second).Unix()
	launches, err := s.deleteWorkflowBatch(ctx, `DELETE FROM workflow_launches WHERE id IN (
	  SELECT id FROM workflow_launches
	  WHERE state = 'failed' AND created_at > 0 AND created_at < ?
	  ORDER BY created_at ASC LIMIT ?)`, cutoff, batchSize)
	if err != nil {
		return 0, 0, err
	}
	snapshots, err := s.deleteWorkflowBatch(ctx, `DELETE FROM workflow_snapshots WHERE id IN (
	  SELECT id FROM workflow_snapshots
	  WHERE created_at > 0 AND created_at < ?
	    AND id NOT IN (SELECT snapshot_id FROM workflow_launches)
	    AND id NOT IN (SELECT snapshot_id FROM workflow_conversations)
	  ORDER BY created_at ASC LIMIT ?)`, cutoff, batchSize)
	return launches, snapshots, err
}

func (s *WorkflowStore) deleteWorkflowBatch(ctx context.Context, query string, args ...any) (int64, error) {
	var n int64
	err := s.base.Write(ctx, func(tx *sql.Tx) (int64, error) {
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, err
		}
		n, err = res.RowsAffected()
		return n, err
	})
	return n, err
}
