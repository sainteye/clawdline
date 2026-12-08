package sessionstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
)

// One row per native conversation, independent of terminal and browser reuse.
// An attempt is recorded before typing; a crash leaves unknown rather than
// silently providing the same instructions again. No prompt text is stored.
const codegraphGuidanceSchema = `CREATE TABLE IF NOT EXISTS codegraph_guidance (
 conversation TEXT PRIMARY KEY, enabled INTEGER NOT NULL, revision INTEGER NOT NULL,
 version TEXT NOT NULL, language TEXT NOT NULL, state TEXT NOT NULL,
 source TEXT NOT NULL
);`

// EnsureCodegraphSchema prepares the guidance records on open.
func EnsureCodegraphSchema(db *sql.DB) error {
	return sqlitedb.ApplyDDL(db, codegraphGuidanceSchema)
}

var ErrCodegraphGuidanceChanged = errors.New("codegraph_guidance_changed")

type CodegraphGuidance struct {
	Enabled                          bool
	Revision                         int64
	Version, Language, State, Source string
}

func readCodegraphGuidance(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, conversation string) (CodegraphGuidance, bool, error) {
	var g CodegraphGuidance
	err := q.QueryRowContext(ctx, `SELECT enabled,revision,version,language,state,source FROM codegraph_guidance WHERE conversation=?`, conversation).Scan(&g.Enabled, &g.Revision, &g.Version, &g.Language, &g.State, &g.Source)
	if errors.Is(err, sql.ErrNoRows) {
		return g, false, nil
	}
	return g, err == nil, sqlitedb.Classify(err)
}

func (s *Store) CodegraphGuidance(ctx context.Context, conversation string) (CodegraphGuidance, bool, error) {
	if err := sqlitedb.Reading(); err != nil {
		return CodegraphGuidance{}, false, err
	}
	return readCodegraphGuidance(ctx, s.base.Reader(), conversation)
}

// Configure uses a compare-and-swap so two browsers cannot overwrite an unseen
// preference. Launch defaults are inserted only when no explicit choice exists.
func (s *Store) ConfigureCodegraphGuidance(ctx context.Context, conversation string, expected int64, enabled, again bool, version, language string, launch bool) (CodegraphGuidance, error) {
	if conversation == "" {
		return CodegraphGuidance{}, ErrCodegraphGuidanceChanged
	}
	var out CodegraphGuidance
	err := s.base.Write(ctx, func(tx *sql.Tx) (int64, error) {
		g, found, err := readCodegraphGuidance(ctx, tx, conversation)
		if err != nil {
			return 0, err
		}
		out = g
		if launch && found {
			return 0, nil
		}
		if !launch && g.Revision != expected {
			return 0, ErrCodegraphGuidanceChanged
		}
		if found && g.Enabled == enabled && !again && g.Version == version {
			return 0, nil
		}
		state, source := "pending", "session"
		if launch {
			state, source = "launch", "launch"
		} else if !found && !enabled && !again {
			state = "off"
		}
		out = CodegraphGuidance{Enabled: enabled, Revision: g.Revision + 1, Version: version, Language: language, State: state, Source: source}
		_, err = tx.ExecContext(ctx, `INSERT INTO codegraph_guidance(conversation,enabled,revision,version,language,state,source) VALUES(?,?,?,?,?,?,?) ON CONFLICT(conversation) DO UPDATE SET enabled=excluded.enabled,revision=excluded.revision,version=excluded.version,language=excluded.language,state=excluded.state,source=excluded.source`, conversation, out.Enabled, out.Revision, out.Version, out.Language, out.State, out.Source)
		return 1, err
	})
	if err != nil && !errors.Is(err, ErrCodegraphGuidanceChanged) {
		return CodegraphGuidance{}, err
	}
	return out, err
}

// Claim atomically consumes the pending revision before any terminal effect.
// Only a proved pre-byte refusal may restore it. Unknown attempts require an
// explicit new revision; automatic retries never infer absence from a graph.
func (s *Store) ClaimCodegraphGuidance(ctx context.Context, conversation string) (CodegraphGuidance, bool, error) {
	var out CodegraphGuidance
	var claimed int64
	err := s.base.Write(ctx, func(tx *sql.Tx) (int64, error) {
		g, found, err := readCodegraphGuidance(ctx, tx, conversation)
		out = g
		if err != nil || !found || g.State != "pending" {
			return 0, err
		}
		res, err := tx.ExecContext(ctx, `UPDATE codegraph_guidance SET state='unknown' WHERE conversation=? AND revision=? AND state='pending'`, conversation, g.Revision)
		if err != nil {
			return 0, err
		}
		claimed, err = res.RowsAffected()
		return claimed, err
	})
	if err != nil {
		return CodegraphGuidance{}, false, err
	}
	return out, claimed == 1, nil
}

func (s *Store) FinishCodegraphGuidance(ctx context.Context, conversation string, revision int64, state string) error {
	if state != "pending" && state != "provided" && state != "unknown" {
		return ErrCodegraphGuidanceChanged
	}
	_, err := s.base.WriteStatement(ctx, `UPDATE codegraph_guidance SET state=? WHERE conversation=? AND revision=? AND state='unknown'`, state, conversation, revision)
	return err
}
