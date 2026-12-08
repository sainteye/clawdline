package workstore

import (
	"database/sql"

	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/opsdocs"
)

// OpsList is OpsList inside a write.
func (t *OpsTx) OpsList(key string) ([]opsdocs.Collection, []opsdocs.Entry, error) {
	return usagestore.OpsList(t.ctx, t.tx, key)
}

func (t *OpsTx) OpsEntry(id string) (opsdocs.Entry, error) {
	return usagestore.ScanOpsEntry(t.tx.QueryRowContext(t.ctx, `SELECT `+usagestore.OpsEntryColumns+` FROM ops_entries WHERE id=?`, id))
}

func (t *OpsTx) OpsCollection(id string) (opsdocs.Collection, error) {
	return usagestore.ScanOpsCollection(t.tx.QueryRowContext(t.ctx,
		`SELECT id,project_key,name,position FROM ops_collections WHERE id=?`, id))
}

// OpsNextPosition is one past the last position in a collection.
func (t *OpsTx) OpsNextPosition(key, collection string) (int64, error) {
	var n sql.NullInt64
	err := t.tx.QueryRowContext(t.ctx, `SELECT MAX(position) FROM ops_entries WHERE project_key=? AND collection=?`,
		key, collection).Scan(&n)
	if err != nil || !n.Valid {
		return 0, err
	}
	return n.Int64 + 1, nil
}

// InsertOpsEntry adds an entry, refused with ErrOpsFull at the Project's
// bound.
func (t *OpsTx) InsertOpsEntry(e opsdocs.Entry) error {
	var n int64
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM ops_entries WHERE project_key=?`, e.ProjectKey).Scan(&n); err != nil {
		return err
	}
	if n >= opsdocs.EntriesPerProjectLimit {
		return ledger.ErrOpsFull
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO ops_entries (`+usagestore.OpsEntryColumns+`)
    VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, e.ID, e.ProjectKey, e.Kind, e.Title, e.TitleSource, e.Collection,
		e.Position, e.Path, e.URL, e.Type, e.Status, e.AccessNote, e.ResolveTerminal, e.ResolveTodo, e.CreatedAt, e.UpdatedAt)
	if err == nil {
		t.wrote++
	}
	return err
}

// PutOpsEntry replaces an existing entry's mutable fields.
func (t *OpsTx) PutOpsEntry(e opsdocs.Entry) error {
	res, err := t.tx.ExecContext(t.ctx, `UPDATE ops_entries SET title=?,title_source=?,collection=?,position=?,path=?,
    url=?,type=?,status=?,access_note=?,resolve_terminal=?,resolve_todo=?,updated_at=? WHERE id=?`,
		e.Title, e.TitleSource, e.Collection, e.Position, e.Path, e.URL, e.Type, e.Status, e.AccessNote,
		e.ResolveTerminal, e.ResolveTodo, e.UpdatedAt, e.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ledger.ErrNoOps
	}
	t.wrote++
	return nil
}

func (t *OpsTx) DeleteOpsEntry(id string) error {
	res, err := t.tx.ExecContext(t.ctx, `DELETE FROM ops_entries WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ledger.ErrNoOps
	}
	if _, err := t.tx.ExecContext(t.ctx, `DELETE FROM ops_pending_renames WHERE entry_id=?`, id); err != nil {
		return err
	}
	t.wrote++
	return nil
}

// InsertOpsCollection adds a collection at the end, refused with ErrOpsFull
// at the Project's bound.
func (t *OpsTx) InsertOpsCollection(c opsdocs.Collection, now int64) (opsdocs.Collection, error) {
	var n int64
	var last sql.NullInt64
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*),MAX(position) FROM ops_collections WHERE project_key=?`,
		c.ProjectKey).Scan(&n, &last); err != nil {
		return c, err
	}
	if n >= opsdocs.CollectionsPerProjectLimit {
		return c, ledger.ErrOpsFull
	}
	if last.Valid {
		c.Position = last.Int64 + 1
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO ops_collections (id,project_key,name,position,created_at,updated_at)
    VALUES (?,?,?,?,?,?)`, c.ID, c.ProjectKey, c.Name, c.Position, now, now)
	if err == nil {
		t.wrote++
	}
	return c, err
}

func (t *OpsTx) PutOpsCollection(c opsdocs.Collection, now int64) error {
	res, err := t.tx.ExecContext(t.ctx, `UPDATE ops_collections SET name=?,position=?,updated_at=? WHERE id=?`,
		c.Name, c.Position, now, c.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ledger.ErrNoOps
	}
	t.wrote++
	return nil
}

// DeleteOpsCollection removes a collection and moves its entries to no
// collection, after the entries already there.
func (t *OpsTx) DeleteOpsCollection(c opsdocs.Collection, now int64) error {
	next, err := t.OpsNextPosition(c.ProjectKey, "")
	if err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(t.ctx, `UPDATE ops_entries SET collection='',position=position+?,updated_at=?
    WHERE project_key=? AND collection=?`, next, now, c.ProjectKey, c.ID); err != nil {
		return err
	}
	res, err := t.tx.ExecContext(t.ctx, `DELETE FROM ops_collections WHERE id=?`, c.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ledger.ErrNoOps
	}
	t.wrote++
	return nil
}

// PutOpsPendingRename records a rename before the disk is touched.
func (t *OpsTx) PutOpsPendingRename(p opsdocs.PendingRename) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT OR REPLACE INTO ops_pending_renames (entry_id,project_key,from_path,to_path)
    VALUES (?,?,?,?)`, p.EntryID, p.ProjectKey, p.From, p.To)
	if err == nil {
		t.wrote++
	}
	return err
}

func (t *OpsTx) DeleteOpsPendingRename(entryID string) error {
	_, err := t.tx.ExecContext(t.ctx, `DELETE FROM ops_pending_renames WHERE entry_id=?`, entryID)
	if err == nil {
		t.wrote++
	}
	return err
}
