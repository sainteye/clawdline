package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// The search table holds one row per message the person or a Bot wrote in a
// conversation, copied from the message facts by triggers in the same
// transaction as every write, so no writer can leave it behind: an older
// daemon writing this database fires the same triggers. It keeps the text
// only of user and assistant messages; notices, work reports and outputs
// never enter it. at_ms orders results newest first across Bots.
const messageSearchSchema = `CREATE TABLE IF NOT EXISTS project_assistant_message_search (
 machine TEXT NOT NULL, bot TEXT NOT NULL, member TEXT NOT NULL,
 conversation TEXT NOT NULL, seq INTEGER NOT NULL, kind TEXT NOT NULL,
 at_ms INTEGER NOT NULL, text TEXT NOT NULL, PRIMARY KEY(machine,bot,member))`

const messageSearchOrderIndex = `CREATE INDEX IF NOT EXISTS project_assistant_message_search_order ON project_assistant_message_search(machine,at_ms)`

// messageSearchRow selects, from a facts row named by alias, the values one
// search row holds. It is shared by the triggers and the backfill.
func messageSearchRow(alias string) string {
	field := func(path string) string { return "json_extract(CAST(" + alias + ".data AS TEXT),'" + path + "')" }
	return alias + ".machine," + alias + ".bot," + alias + ".member," +
		"coalesce(" + field("$.fence.conversation_id") + ",'')," + alias + ".ord," + field("$.kind") + "," +
		"coalesce(CAST(unixepoch(" + field("$.at") + ",'subsec')*1000 AS INTEGER),0)," + field("$.text")
}

func messageSearchWanted(alias string) string {
	field := func(path string) string { return "json_extract(CAST(" + alias + ".data AS TEXT),'" + path + "')" }
	return alias + ".collection='Messages' AND json_valid(CAST(" + alias + ".data AS TEXT)) AND " + field("$.kind") + " IN ('user','assistant') AND " +
		field("$.output") + " IS NULL AND coalesce(" + field("$.text") + ",'')<>''"
}

var messageSearchTriggers = []string{
	`CREATE TRIGGER IF NOT EXISTS project_assistant_message_search_insert AFTER INSERT ON project_assistant_bot_facts
 WHEN ` + messageSearchWanted("NEW") + ` BEGIN
 INSERT OR REPLACE INTO project_assistant_message_search(machine,bot,member,conversation,seq,kind,at_ms,text) SELECT ` + messageSearchRow("NEW") + `; END`,
	`CREATE TRIGGER IF NOT EXISTS project_assistant_message_search_update AFTER UPDATE ON project_assistant_bot_facts
 WHEN OLD.collection='Messages' OR NEW.collection='Messages' BEGIN
 DELETE FROM project_assistant_message_search WHERE machine=OLD.machine AND bot=OLD.bot AND member=OLD.member;
 INSERT OR REPLACE INTO project_assistant_message_search(machine,bot,member,conversation,seq,kind,at_ms,text) SELECT ` + messageSearchRow("NEW") + ` WHERE ` + messageSearchWanted("NEW") + `; END`,
	`CREATE TRIGGER IF NOT EXISTS project_assistant_message_search_delete AFTER DELETE ON project_assistant_bot_facts
 WHEN OLD.collection='Messages' BEGIN
 DELETE FROM project_assistant_message_search WHERE machine=OLD.machine AND bot=OLD.bot AND member=OLD.member; END`,
}

// installMessageSearch creates the table and its triggers, and copies the
// existing messages only when the table is new: from then on the triggers
// keep it, so a restart does not read every message again.
func installMessageSearch(ctx context.Context, tx *sql.Tx) error {
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='project_assistant_message_search'`).Scan(&exists); err != nil {
		return err
	}
	for _, statement := range append([]string{messageSearchSchema, messageSearchOrderIndex}, messageSearchTriggers...) {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	if exists != 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO project_assistant_message_search(machine,bot,member,conversation,seq,kind,at_ms,text)
 SELECT `+messageSearchRow("f")+` FROM project_assistant_bot_facts f WHERE `+messageSearchWanted("f"))
	return err
}

// SearchMessages is a persistence seam, not authentication: the caller checks
// the reader's authority over the machine before and after it. Only Bots the
// roster lists are searched (not hidden, not background workers), and only in
// each Bot's current conversation, the one its chat opens.
// messageSearchHiddenTurn finds the turn that keeps a message out of the
// Bot's own chat, as the read view does: a group room's turn, or a queued turn
// the person withdrew. A turn changes after its messages are written, so this
// is checked when searching rather than by the triggers.
var messageSearchHiddenTurn = `SELECT 1 FROM project_assistant_bot_facts m
 JOIN project_assistant_bot_facts t ON t.machine=m.machine AND t.bot=m.bot AND t.collection='Turns'
 AND t.member=` + safeJSONExtract("m.data", "$.turn_id") + `
 WHERE m.machine=s.machine AND m.bot=s.bot AND m.collection='Messages' AND m.member=s.member
 AND (` + safeJSONType("t.data", "$.room") + `='object' OR (` + safeJSONExtract("t.data", "$.state") + `='cancelled'
 AND ` + safeJSONExtract("t.data", "$.failure") + ` IS NULL AND ` + safeJSONExtract("t.data", "$.started_at") + ` IS NULL))`

func (s *Store) SearchMessages(ctx context.Context, q pa.MessageSearchQuery) (pa.MessageSearchResult, error) {
	out := pa.MessageSearchResult{Bots: []pa.MessageSearchBot{}}
	terms, err := pa.MessageSearchTerms(q.Query)
	if err != nil {
		return out, err
	}
	out.Terms = terms
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	current, err := searchableConversations(ctx, tx, q.MachineID, q.BotID)
	if err != nil {
		return out, err
	}
	if q.BotID != "" && len(current) == 0 {
		return out, failure(pa.NotFound, "bot_id")
	}
	scopes := make([]string, 0, len(current))
	for bot, conversation := range current {
		scopes = append(scopes, bot+"\x1f"+conversation)
	}
	scope, _ := json.Marshal(scopes)
	limit := pa.MaxMessageSearchRows
	if q.BotID != "" {
		limit = pa.MaxMessageSearchFindHits
	}
	where := make([]string, len(terms))
	args := []any{q.MachineID, string(scope)}
	for i, t := range terms {
		where[i] = "instr(lower(s.text),?)>0"
		args = append(args, t)
	}
	args = append(args, limit+1)
	rows, err := tx.QueryContext(ctx, `SELECT s.bot,s.member,s.seq,s.kind,s.at_ms,s.text FROM project_assistant_message_search s
 WHERE s.machine=? AND s.bot||char(31)||s.conversation IN (SELECT value FROM json_each(?)) AND `+strings.Join(where, " AND ")+`
 AND NOT EXISTS(`+messageSearchHiddenTurn+`)
 ORDER BY s.at_ms DESC, s.seq DESC LIMIT ?`, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	index := map[string]int{}
	read := 0
	for rows.Next() {
		var bot, text string
		var hit pa.MessageSearchHit
		var at int64
		if err = rows.Scan(&bot, &hit.MessageID, &hit.Seq, &hit.Kind, &at, &text); err != nil {
			return out, err
		}
		if read == limit {
			out.Truncated = true
			break
		}
		read++
		i, seen := index[bot]
		if !seen {
			i = len(out.Bots)
			index[bot] = i
			out.Bots = append(out.Bots, pa.MessageSearchBot{Key: pa.BotKey{MachineID: q.MachineID, BotID: bot}})
		}
		group := &out.Bots[i]
		group.Count++
		if q.BotID == "" && len(group.Hits) == pa.MaxMessageSearchBotHits {
			continue
		}
		hit.At = time.UnixMilli(at).UTC()
		hit.Snippet = pa.MessageSearchSnippet(text, terms)
		group.Hits = append(group.Hits, hit)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	return out, nil
}

// searchableConversations maps each listed Bot to its current conversation.
func searchableConversations(ctx context.Context, tx *sql.Tx, machine, bot string) (map[string]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT bot,coalesce(json_extract(CAST(data AS TEXT),'$.Conversation.id'),'') FROM project_assistant_bots
 WHERE machine=? AND (?='' OR bot=?) AND json_valid(CAST(data AS TEXT))
 AND json_extract(CAST(data AS TEXT),'$.BackgroundOwner') IS NULL
 AND coalesce(json_extract(CAST(data AS TEXT),'$.Bot.hidden'),0)=0`, machine, bot, bot)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, conversation string
		if err = rows.Scan(&id, &conversation); err != nil {
			return nil, err
		}
		if conversation != "" {
			out[id] = conversation
		}
	}
	return out, rows.Err()
}
