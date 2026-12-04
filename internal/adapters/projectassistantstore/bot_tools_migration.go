package projectassistantstore

import (
	"context"
	"database/sql"
)

// enableExistingDiscovery runs once per database. Bot tools start off, but a
// Bot that already ran Discovery, or whose Project already saved a Discovery
// profile, keeps its inbox: it starts with Discovery enabled. Bots without
// that history keep no tools. It runs at the first start of a build that has
// Bot tools, before anyone can save a Bot's tools, so it never overrides a
// choice; the marker then keeps a Bot the person later turns off from being
// turned on again. Without Discovery tables there is no Discovery history, so
// the database is marked done as well.
func enableExistingDiscovery(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS project_assistant_tool_migrations (id TEXT PRIMARY KEY)`); err != nil {
		return err
	}
	var done, tables int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_tool_migrations WHERE id='discovery'`).Scan(&done); err != nil || done != 0 {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('discovery_rounds','discovery_profiles')`).Scan(&tables); err != nil {
		return err
	}
	if tables != 2 {
		_, err := tx.ExecContext(ctx, `INSERT INTO project_assistant_tool_migrations(id) VALUES('discovery')`)
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE project_assistant_bots AS b
		SET data=CAST(json_set(CAST(b.data AS TEXT),'$.Bot.tools',json('["discovery"]')) AS BLOB)
		WHERE json_extract(CAST(b.data AS TEXT),'$.BackgroundOwner') IS NULL
		AND (EXISTS(SELECT 1 FROM discovery_rounds d WHERE d.machine=b.machine AND d.bot=b.bot)
			OR EXISTS(SELECT 1 FROM discovery_profiles p WHERE p.machine=b.machine
				AND p.project_id=json_extract(CAST(b.data AS TEXT),'$.Bot.project.project_id')))`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO project_assistant_tool_migrations(id) VALUES('discovery')`)
	return err
}
