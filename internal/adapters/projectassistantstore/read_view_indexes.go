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

// botFactReadIndexes keep Bot read-view queries proportional to the active set
// or requested page rather than scanning every historical Turn, WorkLink, or
// Permission JSON payload. Every name begins with project_assistant_bot_fact_
// so schema migration tests treat them as additive fact indexes.
var botFactReadIndexes = []string{
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_room_turns ON project_assistant_bot_facts(machine,bot,collection,json_type(CAST(data AS TEXT),'$.room'),member) WHERE collection='Turns' AND json_type(CAST(data AS TEXT),'$.room')='object'`,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_withdrawn_turns ON project_assistant_bot_facts(machine,bot,collection,json_extract(CAST(data AS TEXT),'$.state'),member) WHERE collection='Turns' AND json_extract(CAST(data AS TEXT),'$.state')='cancelled' AND json_extract(CAST(data AS TEXT),'$.failure') IS NULL AND json_extract(CAST(data AS TEXT),'$.started_at') IS NULL`,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_open_turns ON project_assistant_bot_facts(machine,bot,collection,json_extract(CAST(data AS TEXT),'$.state'),member) WHERE collection='Turns' AND json_extract(CAST(data AS TEXT),'$.state') IN ` + openTurnStatesSQL,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_turn_message ON project_assistant_bot_facts(machine,bot,collection,CAST(json_extract(CAST(data AS TEXT),'$.message_id') AS TEXT),member) WHERE collection='Turns'`,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_work_turn ON project_assistant_bot_facts(machine,bot,collection,CAST(json_extract(CAST(data AS TEXT),'$.turn_id') AS TEXT),member) WHERE collection='WorkLinks'`,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_active_work ON project_assistant_bot_facts(machine,bot,collection,json_extract(CAST(data AS TEXT),'$.state'),member) WHERE collection='WorkLinks' AND json_extract(CAST(data AS TEXT),'$.state') IN ` + activeWorkLinkStatesSQL,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_pending_perms ON project_assistant_bot_facts(machine,bot,collection,json_extract(CAST(data AS TEXT),'$.state'),member) WHERE collection='Permissions' AND json_extract(CAST(data AS TEXT),'$.state')='pending'`,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_answered_memory_perms ON project_assistant_bot_facts(machine,bot,collection,json_extract(CAST(data AS TEXT),'$.state'),json_extract(CAST(data AS TEXT),'$.kind'),member) WHERE collection='Permissions' AND json_extract(CAST(data AS TEXT),'$.state')='answered' AND json_extract(CAST(data AS TEXT),'$.kind')='decision' AND coalesce(json_extract(CAST(data AS TEXT),'$.decision.memory'),'')<>''`,
	`CREATE INDEX IF NOT EXISTS project_assistant_bot_fact_team_perms ON project_assistant_bot_facts(machine,bot,collection,json_extract(CAST(data AS TEXT),'$.action.tool_kind'),member) WHERE collection='Permissions' AND json_extract(CAST(data AS TEXT),'$.anchor_message_seq')>0 AND json_extract(CAST(data AS TEXT),'$.action.tool_kind') IN ('team_create','team_update')`,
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
 AND json_extract(CAST(t.data AS TEXT),'$.state') IN ` + openTurnStatesSQL + `
 AND json_extract(CAST(t.data AS TEXT),'$.state')='unknown'
 AND json_extract(CAST(t.data AS TEXT),'$.failure.field') IN ('restart','restart_confirmed')
 AND ` + ownChatTurnSQL("t.member") + ` AND ` + viewBoundFenceSQL("CAST(t.data AS TEXT)") + `
 ORDER BY anchor DESC,id COLLATE BINARY DESC LIMIT 1
)
` + terminalTail

	// Priority 1: newest message-anchored turn. Find the newest message with a
	// qualifying turn first (single-table ORDER BY m.ord DESC LIMIT 1 stops on
	// the newest matching row without sorting the whole history), then break ties
	// among any multiple turns on that single message by t.member DESC.
	anchoredStmt := strings.TrimSuffix(viewAggregateSQL, " ") + `, anchor_msg AS MATERIALIZED (
 SELECT m.member id,m.ord anchor
 FROM a,project_assistant_bot_facts m
 WHERE m.machine=?1 AND m.bot=?2 AND m.collection='Messages'
 AND EXISTS(
  SELECT 1 FROM project_assistant_bot_facts t
  WHERE t.machine=?1 AND t.bot=?2 AND t.collection='Turns'
  AND CAST(json_extract(CAST(t.data AS TEXT),'$.message_id') AS TEXT)=m.member
  AND ` + ownChatTurnSQL("t.member") + ` AND ` + viewBoundFenceSQL("CAST(t.data AS TEXT)") + `
 )
 ORDER BY m.ord DESC LIMIT 1
), terminal AS MATERIALIZED (
 SELECT ` + viewTurnProjection("CAST(t.data AS TEXT)") + ` j,am.anchor,t.member id
 FROM a,anchor_msg am
 CROSS JOIN project_assistant_bot_facts t ON t.machine=?1 AND t.bot=?2 AND t.collection='Turns'
 AND CAST(json_extract(CAST(t.data AS TEXT),'$.message_id') AS TEXT)=am.id
 WHERE ` + ownChatTurnSQL("t.member") + ` AND ` + viewBoundFenceSQL("CAST(t.data AS TEXT)") + `
 ORDER BY t.member COLLATE BINARY DESC LIMIT 1
)
` + terminalTail

	// Priority 2: fallback only when no message-anchored turn exists.
	orphanStmt := strings.TrimSuffix(viewAggregateSQL, " ") + `, terminal AS MATERIALIZED (
 SELECT ` + viewTurnProjection("CAST(t.data AS TEXT)") + ` j,t.member id
 FROM a,project_assistant_bot_facts t
 WHERE t.machine=?1 AND t.bot=?2 AND t.collection='Turns'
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
