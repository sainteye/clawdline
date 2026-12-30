package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"strings"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (s *Store) List(ctx context.Context, q pa.ListBots) (pa.BotPage, error) {
	return s.ListForReader(ctx, q, "")
}

// ListForReader selects host-authenticated reader state. An empty reader gives
// no unread projection and never consults another reader's cursor.
func (s *Store) ListForReader(ctx context.Context, q pa.ListBots, readerID string) (pa.BotPage, error) {
	page, _, err := s.ListForReaders(ctx, q, readerID, "")
	return page, err
}

// ListForReaders projects primaryReader and an optional secondaryReader over
// the exact same page of Bots in one read-only SQLite transaction.
func (s *Store) ListForReaders(ctx context.Context, q pa.ListBots, primaryReader, secondaryReader string) (pa.BotPage, []pa.BotSummary, error) {
	out := pa.BotPage{Items: []pa.BotSummary{}, Sources: []pa.SourceStatus{}}
	if err := pa.CheckPage(q.PageSize, false); err != nil {
		return out, nil, err
	}
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, nil, err
	}
	defer tx.Rollback()
	cursor := listCursor{Machine: q.MachineID, Query: q.Query}
	if q.Cursor != "" {
		raw, e := base64.RawURLEncoding.DecodeString(q.Cursor)
		if e != nil {
			return out, nil, failure(pa.CursorExpired, "list_cursor")
		}
		if e = json.Unmarshal(raw, &cursor); e != nil || cursor.Machine != q.MachineID || cursor.Query != q.Query {
			return out, nil, failure(pa.CursorExpired, "list_cursor")
		}
		var n int
		if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_bots WHERE machine=? AND bot=?`, cursor.LastMachine, cursor.LastBot).Scan(&n); e != nil {
			return out, nil, e
		}
		if n != 1 {
			return out, nil, failure(pa.CursorExpired, "list_cursor")
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT machine,bot,data FROM project_assistant_bots WHERE (?='' OR machine=?) AND json_extract(CAST(data AS TEXT),'$.BackgroundOwner') IS NULL AND (machine>? OR (machine=? AND bot>?)) ORDER BY machine,bot`, q.MachineID, q.MachineID, cursor.LastMachine, cursor.LastMachine, cursor.LastBot)
	if err != nil {
		return out, nil, err
	}
	defer rows.Close()
	heads := make([]aggregate, 0, min(q.PageSize, 32))
	queryLower := strings.ToLower(q.Query)
	for rows.Next() {
		var machine, id string
		var raw []byte
		if err = rows.Scan(&machine, &id, &raw); err != nil {
			return out, nil, err
		}
		a, err := decodeHead(raw)
		if err != nil {
			return out, nil, err
		}
		if queryLower != "" && !strings.Contains(strings.ToLower(a.Bot.Name), queryLower) {
			continue
		}
		if len(heads) == q.PageSize {
			last := heads[len(heads)-1].Bot.Key
			cursor.LastMachine = last.MachineID
			cursor.LastBot = last.BotID
			raw, _ = json.Marshal(cursor)
			out.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
			break
		}
		heads = append(heads, a)
	}
	if err = rows.Err(); err != nil {
		return out, nil, err
	}
	rows.Close()
	var secondary []pa.BotSummary
	if secondaryReader != "" {
		secondary = make([]pa.BotSummary, 0, len(heads))
	}
	for i := range heads {
		item, err := projectListSummary(ctx, tx, heads[i], primaryReader)
		if err != nil {
			return out, nil, err
		}
		out.Items = append(out.Items, item)
		if secondaryReader != "" {
			sec, err := projectListSummary(ctx, tx, heads[i], secondaryReader)
			if err != nil {
				return out, nil, err
			}
			secondary = append(secondary, sec)
		}
	}
	background, err := activeBackground(ctx, tx, q.MachineID)
	if err != nil {
		return out, nil, err
	}
	commands, err := runningCommandsOn(ctx, tx, q.MachineID)
	if err != nil {
		return out, nil, err
	}
	for i := range out.Items {
		addRosterBackground(&out.Items[i], background[out.Items[i].Bot.Key])
		addRosterCommands(&out.Items[i], commands[out.Items[i].Bot.Key])
	}
	return out, secondary, tx.Commit()
}

// ListBotHeads returns up to limit non-background Bot heads strictly after
// (afterMachine, afterBot) without reading or projecting per-Bot facts
// (Permissions, WorkLinks, Messages, Turns).
func ListBotHeads(ctx context.Context, db *sql.DB, machineID, afterMachine, afterBot string, limit int) ([]pa.Bot, bool, error) {
	if db == nil {
		return nil, false, failure(pa.Disabled, "feature")
	}
	if limit <= 0 {
		limit = pa.MaxPageRows
	}
	rows, err := db.QueryContext(ctx, `SELECT data FROM project_assistant_bots WHERE (?='' OR machine=?) AND json_extract(CAST(data AS TEXT),'$.BackgroundOwner') IS NULL AND (machine>? OR (machine=? AND bot>?)) ORDER BY machine,bot LIMIT ?`, machineID, machineID, afterMachine, afterMachine, afterBot, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := make([]pa.Bot, 0, min(limit, 32))
	hasMore := false
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, false, err
		}
		a, err := decodeHead(raw)
		if err != nil {
			return nil, false, err
		}
		if len(out) == limit {
			hasMore = true
			break
		}
		out = append(out, a.Bot)
	}
	if err = rows.Err(); err != nil {
		return nil, false, err
	}
	return out, hasMore, nil
}
