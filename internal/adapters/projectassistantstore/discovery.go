package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// DiscoveryStore coordinates discovery round lookups, chat evidence, and
// cancellation while sharing the Store Bot locks and roster commit helpers.
type DiscoveryStore struct {
	core *Store
}

func NewDiscoveryStore(core *Store) *DiscoveryStore { return &DiscoveryStore{core: core} }

func insertDiscoveryRound(ctx context.Context, tx *sql.Tx, task pa.BackgroundTask) error {
	d := task.Discovery
	r := d.Round
	if r.ID != task.ID || r.ProjectID != d.Project.ProjectID || r.ProjectName == "" || r.CardMessageID == "" || d.Path == "" {
		return failure(pa.Invalid, "discovery_round")
	}
	sources, err := json.Marshal(r.Sources)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO discovery_rounds(id,machine,bot,project_id,project_path,project_name,
		focus,title,sources,card_message_id,time_budget) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, r.ID, task.Fence.Key.MachineID,
		task.Fence.Key.BotID, r.ProjectID, d.Path, r.ProjectName, r.Focus, r.Title, sources, r.CardMessageID, r.TimeBudget)
	return err
}

func (s *DiscoveryStore) DiscoveryTask(ctx context.Context, key pa.BotKey, round string) (pa.BackgroundTask, error) {
	t, err := readBackgroundTask(ctx, s.core.reader, key, round)
	if err == nil && t.Discovery == nil {
		return t, failure(pa.NotFound, "discovery_round")
	}
	return t, err
}

// StopDiscovery returns the worker to stop when it owns the slot. A queued
// round is cancelled by the same transaction that rules out starting it.
func (s *DiscoveryStore) StopDiscovery(ctx context.Context, key pa.BotKey, round string) (pa.BotKey, error) {
	unlock := s.core.lock(key)
	defer unlock()
	tx, err := s.core.db.BeginTx(ctx, nil)
	if err != nil {
		return pa.BotKey{}, err
	}
	defer tx.Rollback()
	var state, worker string
	err = tx.QueryRowContext(ctx, `SELECT b.state,b.worker FROM project_assistant_background_tasks b
		JOIN discovery_rounds d ON d.id=b.task AND d.bot=b.bot AND d.machine=b.machine
		WHERE b.machine=? AND b.bot=? AND b.task=?`, key.MachineID, key.BotID, round).Scan(&state, &worker)
	if errors.Is(err, sql.ErrNoRows) {
		return pa.BotKey{}, failure(pa.NotFound, "discovery_round")
	}
	if err != nil {
		return pa.BotKey{}, err
	}
	if state == "active" {
		// Fence publication in the same durable transaction as admitting the stop.
		if _, err := tx.ExecContext(ctx, `UPDATE discovery_rounds SET stop_requested_at=coalesce(stop_requested_at,CURRENT_TIMESTAMP)
			WHERE machine=? AND bot=? AND id=?`, key.MachineID, key.BotID, round); err != nil {
			return pa.BotKey{}, err
		}
		return pa.BotKey{MachineID: key.MachineID, BotID: worker}, tx.Commit()
	}
	if state != "waiting" {
		return pa.BotKey{}, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE project_assistant_background_tasks SET state='cancelled',ended_at=CURRENT_TIMESTAMP
		WHERE machine=? AND bot=? AND task=? AND state='waiting'`, key.MachineID, key.BotID, round); err != nil {
		return pa.BotKey{}, err
	}
	if err := noteBackgroundOwner(ctx, tx, key); err != nil {
		return pa.BotKey{}, err
	}
	return pa.BotKey{}, s.core.commitRoster(ctx, tx, key.MachineID)
}

type DiscoveryChatEvidence struct {
	BotID     string `json:"bot_id"`
	MessageID string `json:"message_id"`
	Text      string `json:"text"`
}

// Discovery chat evidence comes from a person's own messages in current,
// listed Bot chats for this exact Project.
var discoveryChat = ` FROM project_assistant_message_search s JOIN project_assistant_bots b
	ON b.machine=s.machine AND b.bot=s.bot
	JOIN project_assistant_bot_facts AS message ON message.machine=s.machine AND message.bot=s.bot
		AND message.collection='Messages' AND message.member=s.member
	WHERE s.machine=? AND s.conversation=json_extract(CAST(b.data AS TEXT),'$.Conversation.id')
	AND json_extract(CAST(b.data AS TEXT),'$.Bot.project.project_id')=?
	AND json_extract(CAST(b.data AS TEXT),'$.BackgroundOwner') IS NULL
	AND coalesce(json_extract(CAST(b.data AS TEXT),'$.Bot.hidden'),0)=0
	AND s.kind='user' AND ` + safeJSONExtract("message.data", "$.exchange") + ` IS NULL
	AND NOT EXISTS(` + messageSearchHiddenTurn + `)`

func (s *DiscoveryStore) DiscoveryChatEvidence(ctx context.Context, machine, project, query string, offset, limit int) ([]DiscoveryChatEvidence, error) {
	rows, err := s.core.reader.QueryContext(ctx, `SELECT s.bot,s.member,s.text`+discoveryChat+
		` AND instr(lower(s.text),lower(?))>0 ORDER BY s.at_ms DESC,s.bot,s.seq DESC LIMIT ? OFFSET ?`,
		machine, project, query, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DiscoveryChatEvidence{}
	for rows.Next() {
		var m DiscoveryChatEvidence
		if err := rows.Scan(&m.BotID, &m.MessageID, &m.Text); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *DiscoveryStore) HasDiscoveryQuote(ctx context.Context, machine, project, message, quote string) (bool, error) {
	var found bool
	err := s.core.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1`+discoveryChat+` AND s.member=? AND trim(s.text)=?)`,
		machine, project, message, quote).Scan(&found)
	return found, err
}
