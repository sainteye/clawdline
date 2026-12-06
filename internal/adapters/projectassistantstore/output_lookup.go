package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// ResolveOutput looks up one committed Bot publication using indexed fact rows
// rather than exporting the Bot's complete event and receipt history.
func (s *Store) ResolveOutput(ctx context.Context, key pa.BotKey, conversation, message, id, artifact string) (pa.Output, string, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return pa.Output{}, "", err
	}
	defer tx.Rollback()

	head, err := loadHead(ctx, tx, key)
	if err != nil {
		return pa.Output{}, "", err
	}
	if head.Bot.Key != key || head.Conversation.ID != conversation {
		return pa.Output{}, "", failure(pa.ScopeDenied, "output_conversation")
	}

	isRoomTurn := func(turnID string) (bool, error) {
		if turnID == "" {
			return false, nil
		}
		var turn pa.Turn
		err := loadFactMember(ctx, tx, key, factTurns, turnID, &turn)
		if errors.Is(err, sql.ErrNoRows) || pa.Code(err) == pa.NotFound {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return turn.Room != nil, nil
	}

	var found *pa.Message
	if artifact == "" {
		var raw []byte
		err := tx.QueryRowContext(ctx, `SELECT data FROM project_assistant_bot_facts WHERE machine=? AND bot=? AND collection=? AND member=?`,
			key.MachineID, key.BotID, factMessages, message).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return pa.Output{}, "", failure(pa.NotFound, "output_message")
		}
		if err != nil {
			return pa.Output{}, "", err
		}
		var m pa.Message
		if err := json.Unmarshal(raw, &m); err != nil {
			return pa.Output{}, "", err
		}
		room, err := isRoomTurn(m.TurnID)
		if err != nil {
			return pa.Output{}, "", err
		}
		if !room {
			projected := app.DisplayArtifactMessage(m, head.ArtifactTitles)
			if projected.Output != nil && projected.Output.ID == id {
				found = &projected
			}
		}
	} else {
		rows, err := tx.QueryContext(ctx,
			`SELECT data FROM project_assistant_bot_facts
			 WHERE machine=? AND bot=? AND collection=?
			   AND json_extract(CAST(data AS TEXT),'$.output.artifact_id')=?
			 ORDER BY ord DESC`,
			key.MachineID, key.BotID, factMessages, artifact)
		if err != nil {
			return pa.Output{}, "", err
		}
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				rows.Close()
				return pa.Output{}, "", err
			}
			var m pa.Message
			if err := json.Unmarshal(raw, &m); err != nil {
				rows.Close()
				return pa.Output{}, "", err
			}
			room, err := isRoomTurn(m.TurnID)
			if err != nil {
				rows.Close()
				return pa.Output{}, "", err
			}
			if room {
				continue
			}
			projected := app.DisplayArtifactMessage(m, head.ArtifactTitles)
			if projected.Output != nil && projected.Output.ArtifactID == artifact {
				found = &projected
				break
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return pa.Output{}, "", err
		}
		rows.Close()
	}

	if found == nil {
		return pa.Output{}, "", failure(pa.NotFound, "output_message")
	}
	if found.Kind != pa.AssistantMessage || found.Fence.Key != key || found.Fence.ConversationID != conversation || found.Fence.Project != head.Bot.Project {
		return pa.Output{}, "", failure(pa.ScopeDenied, "output_message")
	}
	if found.Output.Deleted {
		return pa.Output{}, "", failure(pa.NotFound, "output_deleted")
	}
	if err := pa.ValidateOutput(*found.Output); err != nil {
		return pa.Output{}, "", err
	}
	return *found.Output, found.ID, nil
}

// ResolveInput looks up one committed user input file using indexed fact rows
// rather than exporting the Bot's complete event and receipt history.
func (s *Store) ResolveInput(ctx context.Context, key pa.BotKey, conversation, message, id string) (pa.InputFile, pa.Fence, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return pa.InputFile{}, pa.Fence{}, err
	}
	defer tx.Rollback()

	head, err := loadHead(ctx, tx, key)
	if err != nil {
		return pa.InputFile{}, pa.Fence{}, err
	}
	if head.Bot.Key != key || head.Conversation.ID != conversation {
		return pa.InputFile{}, pa.Fence{}, failure(pa.ScopeDenied, "input_conversation")
	}
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT data FROM project_assistant_bot_facts WHERE machine=? AND bot=? AND collection=? AND member=?`,
		key.MachineID, key.BotID, factMessages, message).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return pa.InputFile{}, pa.Fence{}, failure(pa.NotFound, "input_message")
	}
	if err != nil {
		return pa.InputFile{}, pa.Fence{}, err
	}
	var m pa.Message
	if err := json.Unmarshal(raw, &m); err != nil {
		return pa.InputFile{}, pa.Fence{}, err
	}
	if m.Kind != pa.UserMessage || m.Fence.Project != head.Bot.Project || m.Fence.Key != key || m.Fence.ConversationID != conversation {
		return pa.InputFile{}, pa.Fence{}, failure(pa.NotFound, "input_message")
	}
	if m.TurnID != "" {
		var turn pa.Turn
		err := loadFactMember(ctx, tx, key, factTurns, m.TurnID, &turn)
		if err != nil && !errors.Is(err, sql.ErrNoRows) && pa.Code(err) != pa.NotFound {
			return pa.InputFile{}, pa.Fence{}, err
		}
		if err == nil && turn.State == pa.TurnCancelled && turn.Failure == nil {
			return pa.InputFile{}, pa.Fence{}, failure(pa.NotFound, "input_withdrawn")
		}
	}
	for _, f := range m.Files {
		if f.ID == id && f.Deleted {
			return pa.InputFile{}, pa.Fence{}, failure(pa.NotFound, "input_deleted")
		}
		if f.ID == id {
			return f, m.Fence, nil
		}
	}
	return pa.InputFile{}, pa.Fence{}, failure(pa.NotFound, "input_message")
}
