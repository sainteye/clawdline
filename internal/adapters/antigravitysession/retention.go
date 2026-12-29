package antigravitysession

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

const compactedToolSuffix = "\n… [older tool output compacted]"

// HistoryCompactionReport summarizes one bounded pass of inactive tool-output
// compaction over owned Antigravity/Grok conversation histories.
type HistoryCompactionReport struct {
	Conversations int
	Entries       int64
	SavedBytes    int64
}

// CompactInactiveToolOutputs shrinks large historical tool entries in
// conversations that have no live process, are not busy, and have been
// inactive for at least retention. User/assistant messages and entry ordinals
// are preserved untouched; already-compacted entries are skipped so repeated
// passes are idempotent.
func (h *Host) CompactInactiveToolOutputs(ctx context.Context, now time.Time, retention time.Duration, batch int) (HistoryCompactionReport, error) {
	var rep HistoryCompactionReport
	if h == nil || h.store == nil || retention <= 0 || batch <= 0 {
		return rep, nil
	}
	h.mu.Lock()
	convs := make([]*conversation, 0, len(h.rows))
	for _, c := range h.rows {
		convs = append(convs, c)
	}
	h.mu.Unlock()

	cutoffUnix := now.UTC().Add(-retention).Unix()
	inlineBytes := int(capacity.Default("session.inline_tool_bytes"))
	previewRunes := int(capacity.Default("session.tool_preview_runes"))
	remaining := batch

	for _, c := range convs {
		if remaining <= 0 {
			break
		}
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		entries, saved, err := c.compactInactiveTools(ctx, cutoffUnix, inlineBytes, previewRunes, remaining)
		if err != nil {
			return rep, err
		}
		if entries > 0 {
			rep.Conversations++
			rep.Entries += entries
			rep.SavedBytes += saved
			remaining -= int(entries)
		}
	}
	return rep, nil
}

func (c *conversation) compactInactiveTools(ctx context.Context, cutoffUnix int64, inlineBytes, previewRunes, limit int) (int64, int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.busy || c.client != nil || c.store == nil || c.storeErr != nil {
		return 0, 0, nil
	}
	rowKnown := c.row.Activity.Known()
	if rowKnown && c.row.Activity.At.Unix() >= cutoffUnix {
		return 0, 0, nil
	}
	var maxEntryAt int64
	if err := c.store.db.QueryRowContext(ctx,
		`SELECT coalesce(max(CAST(json_extract(body,'$.at') AS INTEGER)), 0) FROM entries WHERE id=? AND generation=? AND json_valid(body)`,
		c.row.ID, c.generation).Scan(&maxEntryAt); err != nil {
		return 0, 0, err
	}
	if maxEntryAt >= cutoffUnix {
		return 0, 0, nil
	}
	if !rowKnown && maxEntryAt == 0 {
		return 0, 0, nil
	}

	rows, err := c.store.db.QueryContext(ctx,
		`SELECT ordinal, body FROM entries
		 WHERE id=? AND generation=? AND json_valid(body)
		   AND json_extract(body,'$.role')='tool'
		   AND length(body) > ?
		 ORDER BY ordinal ASC
		 LIMIT ?`,
		c.row.ID, c.generation, inlineBytes, limit)
	if err != nil {
		return 0, 0, err
	}
	type pendingUpdate struct {
		ordinal int64
		body    []byte
		saved   int64
	}
	var updates []pendingUpdate
	for rows.Next() {
		var ordinal int64
		var raw []byte
		if err = rows.Scan(&ordinal, &raw); err != nil {
			rows.Close()
			return 0, 0, err
		}
		var e contract.TranscriptEntry
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		compacted, changed := compactStoredToolEntry(e, inlineBytes, previewRunes)
		if !changed {
			continue
		}
		nextRaw, err := json.Marshal(compacted)
		if err != nil || len(nextRaw) >= len(raw) {
			continue
		}
		updates = append(updates, pendingUpdate{
			ordinal: ordinal,
			body:    nextRaw,
			saved:   int64(len(raw) - len(nextRaw)),
		})
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(updates) == 0 {
		return 0, 0, err
	}

	tx, err := c.store.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	var savedTotal int64
	for _, u := range updates {
		if _, err = tx.ExecContext(ctx,
			`UPDATE entries SET body=? WHERE id=? AND generation=? AND ordinal=?`,
			u.body, c.row.ID, c.generation, u.ordinal); err != nil {
			return 0, 0, err
		}
		savedTotal += u.saved
	}
	nextRev := c.revision + 1
	prevRev := c.revision
	c.revision = nextRev
	if err = c.saveRow(tx); err != nil {
		c.revision = prevRev
		return 0, 0, err
	}
	if err = tx.Commit(); err != nil {
		c.revision = prevRev
		return 0, 0, err
	}
	return int64(len(updates)), savedTotal, nil
}

func compactStoredToolEntry(e contract.TranscriptEntry, inlineBytes, previewRunes int) (contract.TranscriptEntry, bool) {
	if e.Role != "tool" || e.Activity == nil {
		return e, false
	}
	size := len(e.Activity.Result)
	for _, change := range e.FileChanges {
		size += len(change.Content) + len(change.UnifiedDiff)
	}
	if size <= inlineBytes {
		return e, false
	}
	a := *e.Activity
	text := []rune(a.Result)
	if len(text) > previewRunes {
		a.Result = string(text[:previewRunes]) + compactedToolSuffix
	} else if len(e.FileChanges) > 0 && a.Result != "" {
		a.Result += compactedToolSuffix
	} else if len(e.FileChanges) > 0 {
		a.Result = "[older tool output compacted]"
	}
	e.Activity = &a
	e.FileChanges = nil
	e.Detail = nil
	return e, true
}
