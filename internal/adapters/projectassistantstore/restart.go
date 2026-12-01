package projectassistantstore

import (
	"context"
	"encoding/json"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// RestartTurn is an active Bot turn read with its binding in one snapshot.
// Native IDs and message contents are deliberately kept out of the result.
type RestartTurn struct {
	BotName, BotID, TurnID string
	CanResume              bool
}

func (s *Store) ActiveRestartTurns(ctx context.Context) ([]RestartTurn, error) {
	// The feature is optional. Avoid creating its schema just to inspect it.
	var exists bool
	err := s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='project_assistant_bot_facts' AND type='table')`).Scan(&exists)
	if err != nil || !exists {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT b.bot, json_extract(CAST(b.data AS TEXT),'$.Bot.name'), t.data, f.data
 FROM project_assistant_bots b
 JOIN project_assistant_bot_facts t ON (t.machine,t.bot,t.collection,t.member) = (b.machine,b.bot,'Turns',json_extract(CAST(b.data AS TEXT),'$.Conversation.active_turn_id'))
 LEFT JOIN project_assistant_bot_facts f ON (f.machine,f.bot,f.collection,f.member) = (t.machine,t.bot,'Bindings',json_extract(CAST(t.data AS TEXT),'$.fence.binding_id'))
 WHERE json_extract(CAST(t.data AS TEXT),'$.state') IN ('running','waiting_permission')
 ORDER BY b.machine, b.bot`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var work []RestartTurn
	for rows.Next() {
		var item RestartTurn
		var rawTurn, rawBinding []byte
		if err = rows.Scan(&item.BotID, &item.BotName, &rawTurn, &rawBinding); err != nil {
			return nil, err
		}
		var t pa.Turn
		if err = json.Unmarshal(rawTurn, &t); err != nil {
			return nil, err
		}
		var binding pa.ExecutionBinding
		if len(rawBinding) > 0 {
			if err = json.Unmarshal(rawBinding, &binding); err != nil {
				return nil, err
			}
		}
		item.TurnID = t.ID
		item.CanResume = pa.RestartableChatTurn(t) && t.StartedAt != nil && t.RestartAttempts < pa.MaxTurnRestartAttempts &&
			binding.Fence == t.Fence && binding.NativeSessionID != "" && !binding.Revoked && pa.RestartSessionMode(binding.Agent) != ""
		work = append(work, item)
	}
	return work, rows.Err()
}
