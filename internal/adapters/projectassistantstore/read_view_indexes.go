package projectassistantstore

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/botreadtrace"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const openTurnStatesSQL = `('accepted','queued','running','waiting_permission','unknown')`

// safeJSONExtract and safeJSONType guard SQLite expression/partial indexes
// against legacy non-JSON BLOB rows so a single corrupted record cannot block
// schema installation or break unrelated Bots.
func safeJSONExtract(col, path string) string {
	return "CASE WHEN json_valid(CAST(" + col + " AS TEXT)) THEN json_extract(CAST(" + col + " AS TEXT),'" + path + "') END"
}

func safeJSONType(col, path string) string {
	return "CASE WHEN json_valid(CAST(" + col + " AS TEXT)) THEN json_type(CAST(" + col + " AS TEXT),'" + path + "') END"
}

var eventBotTracesIndex = `CREATE INDEX IF NOT EXISTS project_assistant_event_bot_traces ON project_assistant_events(machine,bot,seq) WHERE ` + safeJSONExtract("data", "$.kind") + `='trace_updated'`

var botsVisibleIndex = `CREATE INDEX IF NOT EXISTS project_assistant_bots_visible ON project_assistant_bots(machine,coalesce(` + safeJSONExtract("data", "$.Bot.project.project_id") + `,''),bot) WHERE ` + safeJSONExtract("data", "$.BackgroundOwner") + ` IS NULL`

// syncExpressionIndexes replaces expression/partial indexes whose stored
// sqlite_master SQL drifted from the current definition (for example legacy
// indexes created before the safeJSONExtract json_valid guard), which would
// otherwise keep CREATE INDEX IF NOT EXISTS from repairing them and force
// SQLite into full scans.
func syncExpressionIndexes(ctx context.Context, tx *sql.Tx) error {
	all := make([]string, 0, len(botFactReadIndexes)+2)
	all = append(all, botsVisibleIndex)
	all = append(all, botFactReadIndexes...)
	all = append(all, eventBotTracesIndex)
	for _, ddl := range all {
		const prefix = "CREATE INDEX IF NOT EXISTS "
		if !strings.HasPrefix(ddl, prefix) {
			continue
		}
		rest := strings.TrimPrefix(ddl, prefix)
		space := strings.IndexByte(rest, ' ')
		if space <= 0 {
			continue
		}
		name := rest[:space]
		want := "CREATE INDEX " + rest
		var existing sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if strings.TrimSpace(existing.String) == want {
			continue
		}
		if _, err = tx.ExecContext(ctx, `DROP INDEX IF EXISTS `+name); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, ddl); err != nil {
			return err
		}
	}
	return nil
}

// botFactReadIndexes keep Bot read-view queries proportional to the active set
// or requested page rather than scanning every historical Turn, WorkLink, or
// Permission JSON payload. Every name begins with project_assistant_bot_fact_
// so schema migration tests treat them as additive fact indexes.
var botFactReadIndexes = []string{
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_room_turns ON project_assistant_bot_facts(machine,bot,collection,` + safeJSONType("data", "$.room") + `,member) WHERE collection='Turns' AND ` + safeJSONType("data", "$.room") + `='object'`,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_withdrawn_turns ON project_assistant_bot_facts(machine,bot,collection,` + safeJSONExtract("data", "$.state") + `,member) WHERE collection='Turns' AND ` + safeJSONExtract("data", "$.state") + `='cancelled' AND ` + safeJSONExtract("data", "$.failure") + ` IS NULL AND ` + safeJSONExtract("data", "$.started_at") + ` IS NULL`,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_open_turns ON project_assistant_bot_facts(machine,bot,collection,` + safeJSONExtract("data", "$.state") + `,member) WHERE collection='Turns' AND ` + safeJSONExtract("data", "$.state") + ` IN ` + openTurnStatesSQL,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_turn_message ON project_assistant_bot_facts(machine,bot,collection,CAST(` + safeJSONExtract("data", "$.message_id") + ` AS TEXT),member) WHERE collection='Turns'`,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_work_turn ON project_assistant_bot_facts(machine,bot,collection,CAST(` + safeJSONExtract("data", "$.turn_id") + ` AS TEXT),member) WHERE collection='WorkLinks'`,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_active_work ON project_assistant_bot_facts(machine,bot,collection,` + safeJSONExtract("data", "$.state") + `,member) WHERE collection='WorkLinks' AND ` + safeJSONExtract("data", "$.state") + ` IN ` + activeWorkLinkStatesSQL,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_pending_perms ON project_assistant_bot_facts(machine,bot,collection,` + safeJSONExtract("data", "$.state") + `,member) WHERE collection='Permissions' AND ` + safeJSONExtract("data", "$.state") + `='pending'`,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_answered_memory_perms ON project_assistant_bot_facts(machine,bot,collection,` + safeJSONExtract("data", "$.state") + `,` + safeJSONExtract("data", "$.kind") + `,member) WHERE collection='Permissions' AND ` + safeJSONExtract("data", "$.state") + `='answered' AND ` + safeJSONExtract("data", "$.kind") + `='decision' AND coalesce(` + safeJSONExtract("data", "$.decision.memory") + `,'')<>''`,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_team_perms ON project_assistant_bot_facts(machine,bot,collection,` + safeJSONExtract("data", "$.action.tool_kind") + `,member) WHERE collection='Permissions' AND ` + safeJSONExtract("data", "$.anchor_message_seq") + `>0 AND ` + safeJSONExtract("data", "$.action.tool_kind") + ` IN ('team_create','team_update')`,
}

// viewLastTurn selects the newest own-chat bound turn using the same priority
// as the full scan:
//  1. An interrupted restart turn (state='unknown' with restart failure) via open_turns.
//  2. The newest message-anchored turn by walking fact_messages DESC and joining
//     fact_turns via project_assistant_bot_fact_turn_message.
//  3. Only if neither exists, a fallback for any unanchored orphan turn.
//
// Like the original query, if that highest-priority turn is still active rather
// than terminal, LastTurn remains nil.
func viewLastTurn(ctx context.Context, tx *sql.Tx, q app.ReadViewQuery, h app.ReadViewHead, rawBytes *int) (*app.ReadTurnSummary, error) {
	defer botreadtrace.Measure(ctx, "sqlite_last_turn")()
	limit := q.ByteLimit - *rawBytes

	terminalTail := `SELECT CASE WHEN json_extract(j,'$.state') IN ('succeeded','failed','cancelled','unknown') THEN 1 ELSE 0 END,
 CASE WHEN length(CAST(j AS BLOB))<=? THEN j END FROM terminal`

	// Priority 0: interrupted restart unknown turn (partial index open_turns).
	restartStmt := strings.TrimSuffix(viewAggregateSQL, " ") + `, terminal AS MATERIALIZED (
 SELECT ` + viewTurnProjection("CAST(t.data AS TEXT)") + ` j,m.ord anchor,t.member id
 FROM a,project_assistant_bot_facts t
 LEFT JOIN project_assistant_bot_facts m ON m.machine=?1 AND m.bot=?2 AND m.collection='Messages'
 AND m.member=json_extract(CAST(t.data AS TEXT),'$.message_id')
 WHERE t.machine=?1 AND t.bot=?2 AND t.collection='Turns'
 AND ` + safeJSONExtract("t.data", "$.state") + ` IN ` + openTurnStatesSQL + `
 AND ` + safeJSONExtract("t.data", "$.state") + `='unknown'
 AND json_extract(CAST(t.data AS TEXT),'$.failure.field') IN ('restart','restart_confirmed')
 AND ` + ownChatTurnSQL("t.member") + ` AND ` + viewBoundFenceSQL("CAST(t.data AS TEXT)") + `
 ORDER BY anchor DESC,id COLLATE BINARY DESC LIMIT 1
)
` + terminalTail

	// Priority 1: newest standalone message-anchored turn. Steered-in turns
	// (joined_turn_id != '') ran inside another turn and must not shadow the
	// running or terminal turn they joined. Walk messages DESC to stop on the
	// newest matching row without sorting the whole history, then break ties
	// among any multiple turns on that single message by t.member DESC.
	standaloneTurnSQL := `coalesce(` + safeJSONExtract("t.data", "$.joined_turn_id") + `,'')=''`
	anchoredStmt := strings.TrimSuffix(viewAggregateSQL, " ") + `, anchor_msg AS MATERIALIZED (
 SELECT m.member id,m.ord anchor
 FROM a,project_assistant_bot_facts m
 WHERE m.machine=?1 AND m.bot=?2 AND m.collection='Messages'
 AND EXISTS(
  SELECT 1 FROM project_assistant_bot_facts t
  WHERE t.machine=?1 AND t.bot=?2 AND t.collection='Turns'
  AND CAST(` + safeJSONExtract("t.data", "$.message_id") + ` AS TEXT)=m.member
  AND ` + standaloneTurnSQL + `
  AND ` + ownChatTurnSQL("t.member") + ` AND ` + viewBoundFenceSQL("CAST(t.data AS TEXT)") + `
 )
 ORDER BY m.ord DESC LIMIT 1
), terminal AS MATERIALIZED (
 SELECT ` + viewTurnProjection("CAST(t.data AS TEXT)") + ` j,am.anchor,t.member id
 FROM a,anchor_msg am
 CROSS JOIN project_assistant_bot_facts t ON t.machine=?1 AND t.bot=?2 AND t.collection='Turns'
 AND CAST(` + safeJSONExtract("t.data", "$.message_id") + ` AS TEXT)=am.id
 WHERE ` + standaloneTurnSQL + ` AND ` + ownChatTurnSQL("t.member") + ` AND ` + viewBoundFenceSQL("CAST(t.data AS TEXT)") + `
 ORDER BY t.member COLLATE BINARY DESC LIMIT 1
)
` + terminalTail

	// Priority 2: fallback only when no message-anchored turn exists.
	orphanStmt := strings.TrimSuffix(viewAggregateSQL, " ") + `, terminal AS MATERIALIZED (
 SELECT ` + viewTurnProjection("CAST(t.data AS TEXT)") + ` j,t.member id
 FROM a,project_assistant_bot_facts t
 WHERE t.machine=?1 AND t.bot=?2 AND t.collection='Turns'
 AND ` + standaloneTurnSQL + `
 AND ` + ownChatTurnSQL("t.member") + ` AND ` + viewBoundFenceSQL("CAST(t.data AS TEXT)") + `
 AND NOT EXISTS(SELECT 1 FROM project_assistant_bot_facts m
  WHERE m.machine=?1 AND m.bot=?2 AND m.collection='Messages'
  AND m.member=json_extract(CAST(t.data AS TEXT),'$.message_id'))
 ORDER BY id COLLATE BINARY DESC LIMIT 1
)
` + terminalTail

	var isTerminal int
	var raw sql.NullString
	var err error
	for _, stmt := range []string{restartStmt, anchoredStmt, orphanStmt} {
		err = tx.QueryRowContext(ctx, stmt, h.Key.MachineID, h.Key.BotID, limit).Scan(&isTerminal, &raw)
		if !errors.Is(err, sql.ErrNoRows) {
			break
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if isTerminal == 0 {
		return nil, nil
	}
	if !raw.Valid {
		return nil, failure(pa.CapacityFull, "read_view_snapshot_bytes")
	}
	summary, err := viewTurn(raw.String, h)
	if err != nil {
		return nil, err
	}
	*rawBytes += len(raw.String)
	return &summary, nil
}
