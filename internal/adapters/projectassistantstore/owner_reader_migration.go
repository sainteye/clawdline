package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// MigrateOwnerReader idempotently promotes legacy per-device read cursors and
// single/group chat reactions belonging to approved operate-capable local
// devices into the unified ownerReader namespace. Read-only paired devices and
// invited Cloud viewers are never included in legacyReaders.
func MigrateOwnerReader(ctx context.Context, db *sql.DB, machineID, ownerReader string, legacyReaders []string) error {
	if db == nil || machineID == "" || ownerReader == "" || len(legacyReaders) == 0 {
		return nil
	}
	legacySet := make(map[string]struct{}, len(legacyReaders))
	legacyActors := make([]string, 0, len(legacyReaders))
	for _, r := range legacyReaders {
		if r == "" || r == ownerReader {
			continue
		}
		if _, dup := legacySet[r]; dup {
			continue
		}
		legacySet[r] = struct{}{}
		legacyActors = append(legacyActors, pa.HumanReactionID(r))
	}
	if len(legacySet) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := migrateOwnerReadCursors(ctx, tx, machineID, ownerReader, legacySet); err != nil {
		return err
	}
	ownerActor := pa.HumanReactionID(ownerReader)
	if err := migrateOwnerSingleReactions(ctx, tx, machineID, ownerActor, legacyActors); err != nil {
		return err
	}
	if err := migrateOwnerGroupReactions(ctx, tx, machineID, ownerActor, legacyActors); err != nil {
		return err
	}
	return tx.Commit()
}

func sqliteTableExists(ctx context.Context, tx *sql.Tx, name string) (bool, error) {
	var found int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&found)
	return found > 0, err
}

func migrateOwnerReadCursors(ctx context.Context, tx *sql.Tx, machineID, ownerReader string, legacySet map[string]struct{}) error {
	exists, err := sqliteTableExists(ctx, tx, "project_assistant_bots")
	if err != nil || !exists {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT data FROM project_assistant_bots WHERE machine=?`, machineID)
	if err != nil {
		return err
	}
	var updates []aggregate
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return err
		}
		a, err := decodeHead(raw)
		if err != nil {
			rows.Close()
			return err
		}
		if a.BackgroundOwner != nil || len(a.ReadCursors) == 0 {
			continue
		}
		ownerCur, hasOwner := a.ReadCursors[ownerReader]
		bestSeq := int64(0)
		if hasOwner && ownerCur.ConversationID == a.Conversation.ID {
			bestSeq = ownerCur.MessageSeq
		}
		candidate := bestSeq
		for legacy := range legacySet {
			if cur, ok := a.ReadCursors[legacy]; ok && cur.ConversationID == a.Conversation.ID && cur.MessageSeq > candidate {
				candidate = cur.MessageSeq
			}
		}
		if candidate > a.Conversation.LastMessageSeq {
			candidate = a.Conversation.LastMessageSeq
		}
		if candidate > bestSeq {
			a.ReadCursors[ownerReader] = pa.ReadCursor{
				Key:            a.Bot.Key,
				ConversationID: a.Conversation.ID,
				ReaderID:       ownerReader,
				MessageSeq:     candidate,
			}
			updates = append(updates, a)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, a := range updates {
		if err := persistHead(ctx, tx, a, a.Bot.Version); err != nil {
			return err
		}
	}
	return nil
}

func mergeOwnerReactionActors(owner *pa.ReactionActor, ownerActorID string, legacyRows []pa.ReactionActor) pa.ReactionActor {
	hadOwner := owner != nil
	merged := pa.ReactionActor{ID: ownerActorID, Kind: "human", Emojis: []string{}}
	if owner != nil {
		merged = *owner
		merged.ID = ownerActorID
		merged.Kind = "human"
		merged.Own = false
		if merged.Emojis == nil {
			merged.Emojis = []string{}
		}
	}
	added := false
	for _, leg := range legacyRows {
		if leg.Revision > merged.Revision {
			merged.Revision = leg.Revision
		}
		for _, emoji := range leg.Emojis {
			if slices.Contains(merged.Emojis, emoji) {
				continue
			}
			if len(merged.Emojis) < pa.MaxHumanReactions {
				merged.Emojis = append(merged.Emojis, emoji)
				added = true
			}
		}
	}
	if hadOwner && added {
		merged.Revision++
	} else if merged.Revision == 0 && len(merged.Emojis) > 0 {
		merged.Revision = 1
	}
	return merged
}

func inPlaceholders(n int) string {
	return strings.Repeat("?,", n-1) + "?"
}

func migrateOwnerSingleReactions(ctx context.Context, tx *sql.Tx, machineID, ownerActor string, legacyActors []string) error {
	exists, err := sqliteTableExists(ctx, tx, "project_assistant_reactions")
	if err != nil || !exists || len(legacyActors) == 0 {
		return err
	}
	args := make([]any, 0, 1+len(legacyActors))
	args = append(args, machineID)
	for _, a := range legacyActors {
		args = append(args, a)
	}
	placeholders := inPlaceholders(len(legacyActors))
	type msgKey struct{ bot, conversation, message string }
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT bot,conversation,message FROM project_assistant_reactions WHERE machine=? AND actor IN (`+placeholders+`)`, args...)
	if err != nil {
		return err
	}
	var targets []msgKey
	for rows.Next() {
		var k msgKey
		if err := rows.Scan(&k.bot, &k.conversation, &k.message); err != nil {
			rows.Close()
			return err
		}
		targets = append(targets, k)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, k := range targets {
		var ownerPtr *pa.ReactionActor
		var ownerRaw []byte
		err := tx.QueryRowContext(ctx, `SELECT data FROM project_assistant_reactions WHERE machine=? AND bot=? AND conversation=? AND message=? AND actor=?`,
			machineID, k.bot, k.conversation, k.message, ownerActor).Scan(&ownerRaw)
		if err == nil {
			var a pa.ReactionActor
			if err := json.Unmarshal(ownerRaw, &a); err != nil {
				return err
			}
			ownerPtr = &a
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		qArgs := make([]any, 0, 4+len(legacyActors))
		qArgs = append(qArgs, machineID, k.bot, k.conversation, k.message)
		for _, a := range legacyActors {
			qArgs = append(qArgs, a)
		}
		lRows, err := tx.QueryContext(ctx, `SELECT data FROM project_assistant_reactions WHERE machine=? AND bot=? AND conversation=? AND message=? AND actor IN (`+placeholders+`) ORDER BY actor`, qArgs...)
		if err != nil {
			return err
		}
		var legacies []pa.ReactionActor
		for lRows.Next() {
			var raw []byte
			var a pa.ReactionActor
			if err := lRows.Scan(&raw); err != nil {
				lRows.Close()
				return err
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				lRows.Close()
				return err
			}
			legacies = append(legacies, a)
		}
		if err := lRows.Err(); err != nil {
			lRows.Close()
			return err
		}
		lRows.Close()
		merged := mergeOwnerReactionActors(ownerPtr, ownerActor, legacies)
		raw, err := json.Marshal(merged)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO project_assistant_reactions(machine,bot,conversation,message,actor,data) VALUES(?,?,?,?,?,?) ON CONFLICT(machine,bot,conversation,message,actor) DO UPDATE SET data=excluded.data`,
			machineID, k.bot, k.conversation, k.message, ownerActor, raw); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM project_assistant_reactions WHERE machine=? AND bot=? AND conversation=? AND message=? AND actor IN (`+placeholders+`)`, qArgs...); err != nil {
			return err
		}
	}
	return nil
}

func migrateOwnerGroupReactions(ctx context.Context, tx *sql.Tx, machineID, ownerActor string, legacyActors []string) error {
	exists, err := sqliteTableExists(ctx, tx, "project_assistant_group_reactions")
	if err != nil || !exists || len(legacyActors) == 0 {
		return err
	}
	args := make([]any, 0, 1+len(legacyActors))
	args = append(args, machineID)
	for _, a := range legacyActors {
		args = append(args, a)
	}
	placeholders := inPlaceholders(len(legacyActors))
	type lineKey struct {
		grp string
		seq int64
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT grp,seq FROM project_assistant_group_reactions WHERE machine=? AND actor IN (`+placeholders+`)`, args...)
	if err != nil {
		return err
	}
	var targets []lineKey
	for rows.Next() {
		var k lineKey
		if err := rows.Scan(&k.grp, &k.seq); err != nil {
			rows.Close()
			return err
		}
		targets = append(targets, k)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, k := range targets {
		var ownerPtr *pa.ReactionActor
		var ownerRaw []byte
		err := tx.QueryRowContext(ctx, `SELECT data FROM project_assistant_group_reactions WHERE machine=? AND grp=? AND seq=? AND actor=?`,
			machineID, k.grp, k.seq, ownerActor).Scan(&ownerRaw)
		if err == nil {
			var a pa.ReactionActor
			if err := json.Unmarshal(ownerRaw, &a); err != nil {
				return err
			}
			ownerPtr = &a
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		qArgs := make([]any, 0, 3+len(legacyActors))
		qArgs = append(qArgs, machineID, k.grp, k.seq)
		for _, a := range legacyActors {
			qArgs = append(qArgs, a)
		}
		lRows, err := tx.QueryContext(ctx, `SELECT data FROM project_assistant_group_reactions WHERE machine=? AND grp=? AND seq=? AND actor IN (`+placeholders+`) ORDER BY actor`, qArgs...)
		if err != nil {
			return err
		}
		var legacies []pa.ReactionActor
		for lRows.Next() {
			var raw []byte
			var a pa.ReactionActor
			if err := lRows.Scan(&raw); err != nil {
				lRows.Close()
				return err
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				lRows.Close()
				return err
			}
			legacies = append(legacies, a)
		}
		if err := lRows.Err(); err != nil {
			lRows.Close()
			return err
		}
		lRows.Close()
		merged := mergeOwnerReactionActors(ownerPtr, ownerActor, legacies)
		raw, err := json.Marshal(merged)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO project_assistant_group_reactions(machine,grp,seq,actor,data) VALUES(?,?,?,?,?) ON CONFLICT(machine,grp,seq,actor) DO UPDATE SET data=excluded.data`,
			machineID, k.grp, k.seq, ownerActor, raw); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM project_assistant_group_reactions WHERE machine=? AND grp=? AND seq=? AND actor IN (`+placeholders+`)`, qArgs...); err != nil {
			return err
		}
	}
	return nil
}
