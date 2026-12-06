package projectassistantacp

import (
	"context"
	"encoding/json"
	"strings"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// memoryCardMessage tells a Bot in a peer-request or correlated Bot-reply turn
// that its new fact waits on a card in its Memory panel, so it neither retries
// nor claims it is already saved.
const memoryCardMessage = "Not saved yet: the proposal is waiting in your Memory panel for the user to confirm. Do not tell the user it is already saved; continue without waiting, and do not call edit_memory again for it."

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
// the person's memory card in a turn carrying another Bot's request or
// correlated reply.
func (s *ownedMCPServer) memoryEditResult(id string) map[string]string {
	if card, ok := s.tools.(interface{ MemoryNeedsPerson() bool }); ok && card.MemoryNeedsPerson() {
		return map[string]string{"state": "awaiting_person", "idempotency_key": id, "message": memoryCardMessage}
	}
	return map[string]string{"state": "saved", "idempotency_key": id}
}

func editMemoryRefusalReason(code, field string) string {
	switch field {
	case "bot_reply_memory_card_append_only":
		return "Nothing was saved. This turn carries a correlated reply from another Bot, so existing memory cannot be replaced, deleted, or saved as a topic note directly. Use edit_memory with append only to propose a short fact for the user to confirm in your Memory panel (state awaiting_person), or wait for a direct turn from the user to replace, delete, or edit topic notes."
	case "bot_request_memory_card_append_only":
		return "Nothing was saved. This turn is answering a request from another Bot, so existing memory cannot be replaced, deleted, or saved as a topic note directly. Use edit_memory with append only to propose a short fact for the user to confirm in your Memory panel (state awaiting_person), or wait for a direct turn from the user."
	case "bot_reply_memory":
		return "Nothing was saved. Requests from another machine's Bot cannot modify your memory."
	case "background_worker_memory_write":
		return "Nothing was saved. This background worker cannot modify the owner Bot's memory directly."
	case "mcp_memory":
		return "Invalid edit_memory arguments. Provide idempotency_key with either append, old (plus new or delete=true), or note (with expected_revision >= 1), without combining note and short-fact fields."
	case "memory_call":
		return "This turn is missing a valid turn or tool call identifier for edit_memory."
	case "memory_edit":
		return "Invalid memory edit combination. Use append alone, old with new to replace, old with delete=true (and no new) to forget, or note alone."
	case "memory_old":
		return "The old text was not found in your short-fact memory. Call read_memory to inspect exact short-fact entries (short-fact replacement does not edit topic notes)."
	case "memory_old_repeated":
		return "The old text appears more than once in your short-fact memory. Provide a longer, unique snippet from read_memory."
	case "memory_revision":
		if code == string(pa.Invalid) {
			return "note.expected_revision must be at least 1. Call read_memory first to get the current revision."
		}
	case "memory_note_forget":
		return "To forget a topic note, provide note.entry_id and note.expected_revision with forget=true, and omit title, summary, and body."
	case "memory_note":
		return "No topic note matched note.entry_id. Call read_memory to check existing note IDs."
	case "memory_title":
		return "Invalid topic note title. Provide a non-empty UTF-8 title without control characters within the title length limit."
	case "memory_kind":
		return "Invalid memory entry kind."
	case "memory_note_bytes":
		return "The topic note exceeds Clawdline's memory size limit. Shorten the title, summary, or body."
	case "memory":
		if code == string(pa.StaleVersion) {
			return "Memory changed since the revision you passed. Call read_memory to read the latest index and revision, then retry with a new idempotency_key."
		}
	case "memory_proposal":
		return "Memory proposal text must be non-empty valid UTF-8 text."
	case "memory_proposal_bytes":
		return "The proposed short fact exceeds Clawdline's memory proposal length limit. Shorten it to one concise fact."
	case "text":
		if code == string(pa.CapacityFull) {
			return "The memory text exceeds Clawdline's maximum size limit. Shorten it and try again."
		}
		return "Memory text must be non-empty valid UTF-8."
	case "decision_offers":
		return "Nothing was saved because your pending memory proposals and decision cards are at the limit. Wait for the user to resolve existing cards before proposing another."
	case "decision_owner":
		return "Nothing was saved because this turn cannot attach a memory proposal card to the exchange."
	case "decision_exchange":
		if code == string(pa.StaleVersion) {
			return "This turn or exchange state changed before the memory proposal could be recorded."
		}
		return "Nothing was saved because this turn cannot attach a memory proposal card to the exchange."
	case "decision_exchange_pending", "decision_turn":
		return "This turn or exchange state changed before the memory proposal could be recorded."
	case "native_memory":
		return "Memory editing is disabled in this turn (for example during a read-only restart turn)."
	}
	switch code {
	case string(pa.ExecutionEffectUnknown), string(pa.OutcomeUnknown):
		return "The edit outcome is unknown and may already have been applied. Do not switch to a new idempotency_key; retry with the exact same idempotency_key and arguments."
	case string(pa.IdempotencyConflict):
		return "This idempotency_key was already used with different arguments. Reuse the original arguments to replay it, or use a new idempotency_key for a different edit."
	case string(pa.StaleVersion), string(pa.ContextStale):
		return "Memory changed concurrently. Call read_memory to inspect the current entries and revision, then retry with a new idempotency_key."
	case string(pa.StaleGeneration):
		return "This turn is no longer active for memory editing. End the turn and retry from a new turn if needed."
	case string(pa.Disabled):
		return "Memory editing is disabled in this turn."
	case string(pa.NotFound):
		return "The target memory entry was not found. Call read_memory to check current entries."
	case string(pa.Invalid):
		return "Invalid edit_memory request. Check the arguments and try again."
	case string(pa.CapacityFull):
		return "Memory or pending proposal capacity limit was reached. Shorten the text or wait for pending items to be resolved."
	case string(pa.ScopeDenied):
		return "Nothing was saved because this turn is not permitted to perform that memory edit. In turns carrying another Bot's request or correlated reply, only append works (creating a pending card); wait for a direct turn from the user for direct edits."
	default:
		return "edit_memory could not be completed in this turn. Nothing was confirmed saved; check the error code and field before retrying."
	}
}

func mcpMemoryLines(entries []pa.MemoryEntry) []map[string]string {
	out := make([]map[string]string, 0, len(entries))
	for _, e := range entries {
		line := map[string]string{"id": e.ID, "text": e.Text, "memory_group": pa.MemoryGroup(e.LatestAuthor())}
		if e.Kind == pa.TopicMemory {
			line["kind"], line["title"] = e.Kind, e.Title
		}
		out = append(out, line)
	}
	return out
}
