package projectassistantacp

import (
	"context"
	"encoding/json"
	"strings"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// memoryCardMessage tells a Bot answering another Bot that its new fact
// waits on a card in its main chat, so it neither retries nor claims it saved.
const memoryCardMessage = "Not saved yet: the proposal is waiting in your Memory panel. The user can save it later. Continue the collaboration without waiting, and do not call edit_memory again for it."

func (s *ownedMCPServer) readMemoryTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	var q struct {
		EntryID string `json:"entry_id"`
	}
	if mcpDecode(mcpEmpty(arguments), &q) != nil {
		return nil, refusal(pa.Invalid, "mcp_memory")
	}
	if q.EntryID != "" {
		details, ok := s.tools.(app.MemoryDetailTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "mcp_memory_detail")
		}
		detail, err := details.MemoryDetail(ctx, q.EntryID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"entry": detail}, nil
	}
	if indexed, ok := s.tools.(app.MemoryIndexTools); ok {
		index, err := indexed.MemoryIndex(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"revision": index.Revision, "entries": mcpMemoryLines(index.Entries)}, nil
	}
	entries, err := s.tools.Memory(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"entries": mcpMemoryLines(entries)}, nil
}

func (s *ownedMCPServer) searchMemoryTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	var q struct {
		Query string `json:"query"`
	}
	if mcpDecode(arguments, &q) != nil || strings.TrimSpace(q.Query) == "" {
		return nil, refusal(pa.Invalid, "mcp_memory")
	}
	entries, err := s.tools.Memory(ctx)
	if err != nil {
		return nil, err
	}
	found, more := app.SearchMemory(entries, q.Query)
	return map[string]any{"entries": mcpMemoryLines(found), "more": more}, nil
}

func (s *ownedMCPServer) editMemoryTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	var q struct {
		ID     string              `json:"idempotency_key"`
		Append string              `json:"append"`
		Old    string              `json:"old"`
		New    string              `json:"new"`
		Delete bool                `json:"delete"`
		Note   *app.MemoryNoteEdit `json:"note"`
	}
	if mcpDecode(arguments, &q) != nil || q.ID == "" || q.Append == "" && q.Old == "" && q.Note == nil {
		return nil, refusal(pa.Invalid, "mcp_memory")
	}
	if q.Note != nil && (q.Append != "" || q.Old != "" || q.New != "" || q.Delete || q.Note.ExpectedRevision < 1) {
		return nil, refusal(pa.Invalid, "mcp_memory")
	}
	if err := s.tools.EditMemory(ctx, q.ID, app.MemoryEdit{Append: q.Append, Old: q.Old, New: q.New, Delete: q.Delete, Note: q.Note}); err != nil {
		return nil, err
	}
	return s.memoryEditResult(q.ID), nil
}

// memoryEditResult is a successful edit_memory's answer: saved, or waiting on
// the person's memory card in a turn that answers another Bot.
func (s *ownedMCPServer) memoryEditResult(id string) map[string]string {
	if card, ok := s.tools.(interface{ MemoryNeedsPerson() bool }); ok && card.MemoryNeedsPerson() {
		return map[string]string{"state": "awaiting_person", "idempotency_key": id, "message": memoryCardMessage}
	}
	return map[string]string{"state": "saved", "idempotency_key": id}
}

func mcpMemoryLines(entries []pa.MemoryEntry) []map[string]string {
	out := make([]map[string]string, 0, len(entries))
	for _, e := range entries {
		line := map[string]string{"id": e.ID, "text": e.Text}
		if e.Kind == pa.TopicMemory {
			line["kind"], line["title"] = e.Kind, e.Title
		}
		out = append(out, line)
	}
	return out
}
