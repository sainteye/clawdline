package usagestore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/domain/opsdocs"
)

// The Ops documents list (docs/ops-documents.md). Its rows live in this
// database beside the Session to-dos, so that asking a Session to read a link
// changes the entry and adds the to-do in one Work v2 transaction.

const opsSchema = `
CREATE TABLE IF NOT EXISTS ops_collections (
  id          TEXT PRIMARY KEY,
  project_key TEXT NOT NULL,
  name        TEXT NOT NULL,
  position    INTEGER NOT NULL,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS ops_collections_project ON ops_collections(project_key);
CREATE TABLE IF NOT EXISTS ops_entries (
  id               TEXT PRIMARY KEY,
  project_key      TEXT NOT NULL,
  kind             TEXT NOT NULL CHECK (kind IN ('file','link')),
  title            TEXT NOT NULL,
  title_source     TEXT NOT NULL,
  collection       TEXT NOT NULL DEFAULT '',
  position         INTEGER NOT NULL,
  path             TEXT NOT NULL DEFAULT '',
  url              TEXT NOT NULL DEFAULT '',
  type             TEXT NOT NULL,
  status           TEXT NOT NULL,
  access_note      TEXT NOT NULL DEFAULT '',
  resolve_terminal TEXT NOT NULL DEFAULT '',
  resolve_todo     TEXT NOT NULL DEFAULT '',
  created_at       INTEGER NOT NULL,
  updated_at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS ops_entries_project ON ops_entries(project_key);
CREATE TABLE IF NOT EXISTS ops_pending_renames (
  entry_id    TEXT PRIMARY KEY,
  project_key TEXT NOT NULL,
  from_path   TEXT NOT NULL,
  to_path     TEXT NOT NULL
);
`

func EnsureOpsSchema(db *sql.DB) error {
	_, err := db.Exec(opsSchema)
	return err
}

// ErrNoOps is an Ops entry or collection id this store does not hold.
var ErrNoOps = errors.New("no Ops entry or collection has that id")

// ErrOpsFull is a Project already holding as many entries or collections as
// it keeps; nothing was written.
var ErrOpsFull = errors.New("the Project's Ops list is full")

const OpsEntryColumns = `id,project_key,kind,title,title_source,collection,position,path,url,type,status,
access_note,resolve_terminal,resolve_todo,created_at,updated_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func ScanOpsEntry(r rowScanner) (opsdocs.Entry, error) {
	var e opsdocs.Entry
	err := r.Scan(&e.ID, &e.ProjectKey, &e.Kind, &e.Title, &e.TitleSource, &e.Collection, &e.Position,
		&e.Path, &e.URL, &e.Type, &e.Status, &e.AccessNote, &e.ResolveTerminal, &e.ResolveTodo,
		&e.CreatedAt, &e.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNoOps
	}
	return e, err
}

func ScanOpsCollection(r rowScanner) (opsdocs.Collection, error) {
	var c opsdocs.Collection
	err := r.Scan(&c.ID, &c.ProjectKey, &c.Name, &c.Position)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNoOps
	}
	return c, err
}

type opsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func OpsList(ctx context.Context, q opsQuerier, key string) ([]opsdocs.Collection, []opsdocs.Entry, error) {
	collections := []opsdocs.Collection{}
	rows, err := q.QueryContext(ctx, `SELECT id,project_key,name,position FROM ops_collections
    WHERE project_key=? ORDER BY position, rowid`, key)
	if err != nil {
		return nil, nil, sqlitedb.Classify(err)
	}
	for rows.Next() {
		c, err := ScanOpsCollection(rows)
		if err != nil {
			rows.Close()
			return nil, nil, err
		}
		collections = append(collections, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	entries := []opsdocs.Entry{}
	rows, err = q.QueryContext(ctx, `SELECT `+OpsEntryColumns+` FROM ops_entries
    WHERE project_key=? ORDER BY collection, position, rowid`, key)
	if err != nil {
		return nil, nil, sqlitedb.Classify(err)
	}
	defer rows.Close()
	for rows.Next() {
		e, err := ScanOpsEntry(rows)
		if err != nil {
			return nil, nil, err
		}
		entries = append(entries, e)
	}
	return collections, entries, rows.Err()
}

// OpsList is every collection and entry filed under one canonical key.
func (s *LibraryStore) OpsList(ctx context.Context, key string) ([]opsdocs.Collection, []opsdocs.Entry, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, nil, err
	}
	return OpsList(ctx, s.base.Reader(), key)
}

// OpsEntry is one entry by id, whatever Project it belongs to.
func (s *LibraryStore) OpsEntry(ctx context.Context, id string) (opsdocs.Entry, error) {
	if err := sqlitedb.Reading(); err != nil {
		return opsdocs.Entry{}, err
	}
	return ScanOpsEntry(s.base.Reader().QueryRowContext(ctx, `SELECT `+OpsEntryColumns+` FROM ops_entries WHERE id=?`, id))
}

// OpsPendingRenames is every rename recorded and not yet settled.
func (s *LibraryStore) OpsPendingRenames(ctx context.Context) ([]opsdocs.PendingRename, error) {
	if err := sqlitedb.Reading(); err != nil {
		return nil, err
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT entry_id,project_key,from_path,to_path FROM ops_pending_renames ORDER BY rowid`)
	if err != nil {
		return nil, sqlitedb.Classify(err)
	}
	defer rows.Close()
	var out []opsdocs.PendingRename
	for rows.Next() {
		var p opsdocs.PendingRename
		if err := rows.Scan(&p.EntryID, &p.ProjectKey, &p.From, &p.To); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// OpsTodoState is where one direct to-do is: unsent, sent, read, done or
// missing.
func (s *LibraryStore) OpsTodoState(ctx context.Context, id string) (string, error) {
	if err := sqlitedb.Reading(); err != nil {
		return "", err
	}
	var sent, read, completed sql.NullInt64
	err := s.base.Reader().QueryRowContext(ctx, `SELECT sent_at,read_at,completed_at FROM session_direct_todos WHERE id=?`, id).
		Scan(&sent, &read, &completed)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "missing", nil
	case err != nil:
		return "", err
	case completed.Valid && completed.Int64 > 0:
		return "done", nil
	case read.Valid && read.Int64 > 0:
		return "read", nil
	case sent.Valid && sent.Int64 > 0:
		return "sent", nil
	}
	return "unsent", nil
}
