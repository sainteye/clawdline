// Package projectassistantstore implements feature-owned SQLite persistence.
// The caller owns the database, authorization and existing Project authority.
package projectassistantstore

import (
	"context"
	"database/sql"
	"os"
	"strings"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type Installer struct{}

var _ app.SchemaInstaller = Installer{}

func (Installer) Version() int { return pa.SchemaVersion }

// The pilot's identity comes from this installation's configuration.
func configureMainRequestPilot(ctx context.Context, tx *sql.Tx) error {
	value := os.Getenv("CLAWDLINE_BOT_MAIN_REQUESTS_PILOT")
	if value == "" {
		return nil
	}
	machine, bot, ok := strings.Cut(value, "/")
	if !ok || machine == "" || bot == "" {
		return failure(pa.Invalid, "main_request_pilot")
	}
	result, err := tx.ExecContext(ctx, `UPDATE project_assistant_bots SET peer_requests_in_main=1 WHERE machine=? AND bot=? AND json_extract(CAST(data AS TEXT),'$.BackgroundOwner') IS NULL AND coalesce(json_extract(CAST(data AS TEXT),'$.Bot.hidden'),0)=0`, machine, bot)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return failure(pa.NotFound, "main_request_pilot")
	}
	return err
}

// Install is transactional, repeatable and leaves the host user_version alone.
func (Installer) Install(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = checkCloudHookSchema(ctx, tx); err != nil {
		return err
	}
	// Inspect before any feature DDL or backfill. A future (or invalid) source
	// must remain untouched even when it is missing one of our known tables.
	var exists int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='project_assistant_schema'`).Scan(&exists); err != nil {
		return err
	}
	version := pa.SchemaVersion
	if exists != 0 {
		if err = tx.QueryRowContext(ctx, `SELECT version FROM project_assistant_schema WHERE id=1`).Scan(&version); err != nil {
			return err
		}
		if version < 1 || version > pa.SchemaVersion {
			return failure(pa.Unsupported, "schema_version")
		}
	}
	if _, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS project_assistant_schema (id INTEGER PRIMARY KEY CHECK(id=1), version INTEGER NOT NULL)`); err != nil {
		return err
	}
	if exists == 0 {
		if _, err = tx.ExecContext(ctx, `INSERT INTO project_assistant_schema(id,version) VALUES(1,?)`, pa.SchemaVersion); err != nil {
			return err
		}
	}
	for _, statement := range []string{
		networkSettingsSchema,
		towerFloorsSchema,
		towerFloorVersionsSchema,
		charterVersionsSchema,
		charterIdemIndex,
		charterProposalsSchema,
		charterReadsSchema,
		charterConflictsSchema,
		charterChecksSchema,
		reactionsSchema,
		handoffCardSchema,
		dreamStateSchema,
		dreamRunsSchema,
		handoffReceiptSchema,
		backgroundTaskSchema,
		runningCommandsSchema,
		`CREATE UNIQUE INDEX IF NOT EXISTS project_assistant_background_worker ON project_assistant_background_tasks(machine,worker) WHERE worker<>''`,
		`CREATE INDEX IF NOT EXISTS project_assistant_background_waiting ON project_assistant_background_tasks(machine,bot,state,order_id)`,
		`CREATE TABLE IF NOT EXISTS project_assistant_connector_holds(source TEXT NOT NULL,bot TEXT NOT NULL,connector TEXT NOT NULL,scope TEXT NOT NULL,revision INTEGER NOT NULL,id TEXT NOT NULL,PRIMARY KEY(source,id))`,
		`CREATE TABLE IF NOT EXISTS project_assistant_connector_credentials(source TEXT NOT NULL,bot TEXT NOT NULL,connector TEXT NOT NULL,id TEXT NOT NULL,scope TEXT NOT NULL,state TEXT NOT NULL,revision INTEGER NOT NULL,PRIMARY KEY(source,bot,connector))`,
		`CREATE TABLE IF NOT EXISTS project_assistant_login_kinds (source TEXT NOT NULL,id TEXT NOT NULL,kind TEXT NOT NULL,PRIMARY KEY(source,id))`,
		`CREATE TABLE IF NOT EXISTS project_assistant_login_profiles (source TEXT NOT NULL,id TEXT NOT NULL,agent TEXT NOT NULL,name TEXT NOT NULL,state TEXT NOT NULL,revision INTEGER NOT NULL,removed INTEGER NOT NULL,PRIMARY KEY(source,id))`,
		`CREATE TABLE IF NOT EXISTS project_assistant_login_holds (source TEXT NOT NULL,profile TEXT NOT NULL,id TEXT NOT NULL,PRIMARY KEY(source,profile,id))`,
		`CREATE TABLE IF NOT EXISTS project_assistant_cloud_hook_schema (id INTEGER PRIMARY KEY CHECK(id=1), version INTEGER NOT NULL CHECK(version=1))`,
		`INSERT OR IGNORE INTO project_assistant_cloud_hook_schema(id,version) VALUES(1,1)`,
		`CREATE TABLE IF NOT EXISTS project_assistant_cloud_hooks (account TEXT NOT NULL, machine TEXT NOT NULL, revision INTEGER NOT NULL CHECK(revision>0), fingerprint TEXT NOT NULL, PRIMARY KEY(account,machine))`,
		`CREATE TABLE IF NOT EXISTS project_assistant_cloud_hook_pending (account TEXT NOT NULL, machine TEXT NOT NULL, data BLOB NOT NULL, PRIMARY KEY(account,machine))`,
		`CREATE TABLE IF NOT EXISTS project_assistant_exchanges (machine TEXT NOT NULL, id TEXT NOT NULL, source TEXT NOT NULL, target TEXT NOT NULL, outstanding INTEGER NOT NULL, revision INTEGER NOT NULL, data BLOB NOT NULL, PRIMARY KEY(machine,id))`,
		`CREATE INDEX IF NOT EXISTS project_assistant_exchange_pending ON project_assistant_exchanges(machine,outstanding,source)`,
		`CREATE INDEX IF NOT EXISTS project_assistant_exchange_reply_pending ON project_assistant_exchanges(machine,source) WHERE json_extract(CAST(data AS TEXT),'$.delivery') IN ('waiting','queued')`,
		`CREATE TABLE IF NOT EXISTS project_assistant_lead_setup (machine TEXT PRIMARY KEY)`,
		`CREATE TABLE IF NOT EXISTS project_assistant_agent_rests (machine TEXT NOT NULL, agent TEXT NOT NULL, data BLOB NOT NULL, PRIMARY KEY(machine,agent))`,
		`CREATE TABLE IF NOT EXISTS project_assistant_bots (machine TEXT NOT NULL, bot TEXT NOT NULL, version INTEGER NOT NULL CHECK(version>0), data BLOB NOT NULL, PRIMARY KEY(machine,bot))`,
		botsVisibleIndex,
		botFactsSchema,
		botFactsOrderIndex,
		botFactsMemberIndex,
		botFactReadIndexes[0],
		botFactReadIndexes[1],
		botFactReadIndexes[2],
		botFactReadIndexes[3],
		botFactReadIndexes[4],
		botFactReadIndexes[5],
		botFactReadIndexes[6],
		botFactReadIndexes[7],
		botFactReadIndexes[8],
		`CREATE TABLE IF NOT EXISTS project_assistant_events (seq INTEGER PRIMARY KEY AUTOINCREMENT, machine TEXT NOT NULL, bot TEXT NOT NULL, event_id TEXT NOT NULL, data BLOB NOT NULL, UNIQUE(machine,event_id))`,
		eventRetentionSchema,
		`CREATE INDEX IF NOT EXISTS project_assistant_event_bot ON project_assistant_events(machine,bot,seq)`,
		eventBotTracesIndex,
		`CREATE INDEX IF NOT EXISTS project_assistant_event_machine ON project_assistant_events(machine,seq)`,
		`CREATE TABLE IF NOT EXISTS project_assistant_roster_changes (seq INTEGER PRIMARY KEY AUTOINCREMENT, machine TEXT NOT NULL, bot TEXT NOT NULL, project TEXT NOT NULL, conversation TEXT NOT NULL, generation INTEGER NOT NULL, binding TEXT NOT NULL, removed INTEGER NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS project_assistant_roster_machine ON project_assistant_roster_changes(machine,seq)`,
		`CREATE INDEX IF NOT EXISTS project_assistant_roster_bot ON project_assistant_roster_changes(machine,bot,seq)`,
		`INSERT INTO project_assistant_roster_changes(machine,bot,project,conversation,generation,binding,removed) SELECT b.machine,b.bot,json_extract(CAST(b.data AS TEXT),'$.Bot.project'),json_extract(CAST(b.data AS TEXT),'$.Conversation.id'),json_extract(CAST(b.data AS TEXT),'$.Conversation.generation'),json_extract(CAST(b.data AS TEXT),'$.Conversation.binding_id'),0 FROM project_assistant_bots b WHERE json_extract(CAST(b.data AS TEXT),'$.BackgroundOwner') IS NULL AND NOT EXISTS(SELECT 1 FROM project_assistant_roster_changes c WHERE c.machine=b.machine AND c.bot=b.bot)`,
		`CREATE TABLE IF NOT EXISTS project_assistant_routines (machine TEXT NOT NULL, bot TEXT NOT NULL, id TEXT NOT NULL, deleted INTEGER NOT NULL, data BLOB NOT NULL, PRIMARY KEY(machine,bot,id))`,
		// Older forget operations tombstoned follow-ups only in the JSON.
		// Restore the derived flag without rewriting a definition or its history.
		`UPDATE project_assistant_routines SET deleted=1 WHERE deleted=0 AND
		 CASE WHEN json_valid(CAST(data AS TEXT)) THEN
		  json_extract(CAST(data AS TEXT),'$.follow_up')=1 AND json_extract(CAST(data AS TEXT),'$.deleted')=1
		 ELSE 0 END`,
		`CREATE TABLE IF NOT EXISTS project_assistant_routine_hooks (machine TEXT NOT NULL, bot TEXT NOT NULL, id TEXT NOT NULL, secret TEXT NOT NULL, PRIMARY KEY(machine,bot,id))`,
		`CREATE TABLE IF NOT EXISTS project_assistant_routine_runs (machine TEXT NOT NULL, bot TEXT NOT NULL, id TEXT NOT NULL, routine TEXT NOT NULL, state TEXT NOT NULL, published INTEGER NOT NULL, finished TEXT NOT NULL, data BLOB NOT NULL, PRIMARY KEY(machine,bot,id))`,
		`CREATE UNIQUE INDEX IF NOT EXISTS project_assistant_routine_pending ON project_assistant_routine_runs(machine,bot,routine) WHERE state='queued'`,
		`CREATE UNIQUE INDEX IF NOT EXISTS project_assistant_routine_delivery ON project_assistant_routine_runs(machine,bot,routine,json_extract(CAST(data AS TEXT),'$.delivery_id')) WHERE json_extract(CAST(data AS TEXT),'$.delivery_id') IS NOT NULL`,
		`CREATE TABLE IF NOT EXISTS project_assistant_receipts (machine TEXT NOT NULL, bot TEXT NOT NULL, operation TEXT NOT NULL, command_key TEXT NOT NULL, receipt_id TEXT NOT NULL, data BLOB NOT NULL, PRIMARY KEY(machine,bot,operation,command_key), UNIQUE(machine,bot,receipt_id))`,
	} {
		if _, err = tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	if err = syncExpressionIndexes(ctx, tx); err != nil {
		return err
	}
	if err = addCharterPlaybookColumns(ctx, tx); err != nil {
		return err
	}
	if err = addColumns(ctx, tx, "project_assistant_bots", []struct{ name, ddl string }{
		{"peer_requests_in_main", `ALTER TABLE project_assistant_bots ADD COLUMN peer_requests_in_main INTEGER NOT NULL DEFAULT 1`},
	}); err != nil {
		return err
	}
	if err = addColumns(ctx, tx, "project_assistant_exchanges", []struct{ name, ddl string }{
		{"working", `ALTER TABLE project_assistant_exchanges ADD COLUMN working INTEGER NOT NULL DEFAULT 0`},
		{"follow_up_work_id", `ALTER TABLE project_assistant_exchanges ADD COLUMN follow_up_work_id TEXT NOT NULL DEFAULT ''`},
		{"follow_up_title", `ALTER TABLE project_assistant_exchanges ADD COLUMN follow_up_title TEXT NOT NULL DEFAULT ''`},
	}); err != nil {
		return err
	}
	// V19 handles same-machine Bot-to-Bot requests in the recipient's main
	// conversation by default for visible Bots so they keep their conversation
	// and memory; hidden Bots and background workers remain at 0.
	if exists != 0 && version < 19 {
		if _, err = tx.ExecContext(ctx, `UPDATE project_assistant_bots SET peer_requests_in_main=1 WHERE json_extract(CAST(data AS TEXT),'$.BackgroundOwner') IS NULL AND coalesce(json_extract(CAST(data AS TEXT),'$.Bot.hidden'),0)=0`); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE project_assistant_bots SET peer_requests_in_main=0 WHERE json_extract(CAST(data AS TEXT),'$.BackgroundOwner') IS NOT NULL OR coalesce(json_extract(CAST(data AS TEXT),'$.Bot.hidden'),0)=1`); err != nil {
			return err
		}
	}
	if err = configureMainRequestPilot(ctx, tx); err != nil {
		return err
	}
	if err = enableExistingDiscovery(ctx, tx); err != nil {
		return err
	}
	// V17 stores each Bot's messages, turns, bindings, permissions and work
	// links one member per row. The members move unchanged; the Bot row keeps
	// every other byte. A missing or repeated member identity fails the
	// whole migration rather than dropping a fact.
	if exists != 0 && version < 17 {
		if err = splitBotFacts(ctx, tx); err != nil {
			return err
		}
	}
	// V15 keeps independent workspace and exchange identities out of older writers.
	// V14 keeps private background workers out of older writers and rosters.
	// V13 protects terminal quota attempt facts from older writers.
	// V12 protects named topic-note metadata and index-only context from old writers.
	// V8 makes login kind durable; old source-owned profiles are accounts.
	// Backfill only during migration. Missing kind authority in schema8 must
	// refuse, never silently turn an encrypted-key identity into an account.
	if version < 8 {
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO project_assistant_login_kinds(source,id,kind) SELECT source,id,'account' FROM project_assistant_login_profiles`); err != nil {
			return err
		}
	}
	// V7 protects managed login and extension selections and adds source-owned login holds.
	// V6 protects Agent configuration and notification choices from older writers.
	// V5 preserves human artifact title overlays; older readers refuse before rewriting them.
	// V4 protects hook capabilities, follow-up provenance and retry state that older readers do
	// not understand. No historical JSON, event or receipt is decoded/rebuilt.
	// The message search table is derived from the message facts and kept by
	// triggers, so it needs no schema version of its own.
	if err = installMessageSearch(ctx, tx); err != nil {
		return err
	}
	// Keep the metadata update last so failure rolls back the additive DDL too.
	if version < pa.SchemaVersion {
		if _, err = tx.ExecContext(ctx, `UPDATE project_assistant_schema SET version=? WHERE id=1 AND version=?`, pa.SchemaVersion, version); err != nil {
			return err
		}
	}
	if err = tx.QueryRowContext(ctx, `SELECT version FROM project_assistant_schema WHERE id=1`).Scan(&version); err != nil {
		return err
	}
	if version != pa.SchemaVersion {
		return failure(pa.Unsupported, "schema_version")
	}
	return tx.Commit()
}
