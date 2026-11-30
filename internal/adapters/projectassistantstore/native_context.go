package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func loadFactMember(ctx context.Context, r reader, key pa.BotKey, collection, member string, v any) error {
	var data []byte
	err := r.QueryRowContext(ctx, `SELECT data FROM project_assistant_bot_facts WHERE machine=? AND bot=? AND collection=? AND member=?`, key.MachineID, key.BotID, collection, member).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return sql.ErrNoRows
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// ReadNativeContextFacts keeps optional chat status off the writer. Read the
// live turn and its current binding from the same committed Bot version
// without deserializing the Bot's full history.
func (s *Store) ReadNativeContextFacts(ctx context.Context, key pa.BotKey, turnID string) (app.NativeContextFacts, error) {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return app.NativeContextFacts{}, err
	}
	defer tx.Rollback()
	a, err := loadHead(ctx, tx, key)
	if err != nil {
		return app.NativeContextFacts{}, err
	}
	facts := app.NativeContextFacts{Bot: a.Bot, Conversation: a.Conversation, Memory: a.Memory}
	if turnID != "" {
		var turn pa.Turn
		if err = loadFactMember(ctx, tx, key, factTurns, turnID, &turn); err == nil {
			facts.Turn = &turn
		} else if !errors.Is(err, sql.ErrNoRows) {
			return app.NativeContextFacts{}, err
		}
	}
	if a.Conversation.BindingID != "" {
		var binding pa.ExecutionBinding
		if err = loadFactMember(ctx, tx, key, factBindings, a.Conversation.BindingID, &binding); err == nil {
			facts.Binding = &binding
		} else if !errors.Is(err, sql.ErrNoRows) {
			return app.NativeContextFacts{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return app.NativeContextFacts{}, err
	}
	return facts, nil
}
