package projectassistant

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

const TopicMemory = "note"

const (
	HumanMemorySource       = "human"
	HumanCardEditSource     = "human_edit"
	ApprovedBotMemorySource = "bot_approved"
	memoryCardPrefix        = "card-"
	memoryCardHashBytes     = 8
)

const memoryPrecedence = "Follow the team charter first, then its assigned playbooks, then your standing instructions. If memories conflict, use person_written memory for this Bot first, shared memory from the person second, and bot_derived memory last, including your own edits and daily memory organization."

func MemoryPrecedenceOpening() string {
	return "<memory_precedence>\n" + memoryPrecedence + "\n</memory_precedence>\n"
}

func MemoryProposalEntryID(offerID string) string {
	sum := sha256.Sum256([]byte(offerID))
	return memoryCardPrefix + hex.EncodeToString(sum[:memoryCardHashBytes])
}

func isMemoryProposalEntry(id string) bool {
	hash, ok := strings.CutPrefix(id, memoryCardPrefix)
	if !ok || len(hash) != hex.EncodedLen(memoryCardHashBytes) {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}

func PersonMemorySource(entryID string) string {
	if isMemoryProposalEntry(entryID) {
		return HumanCardEditSource
	}
	return HumanMemorySource
}

// MemoryAuthor exposes the latest writer without returning provenance IDs.
func MemoryAuthor(entryID string, source MemorySource) string {
	switch source.Kind {
	case HumanCardEditSource:
		return HumanMemorySource
	case HumanMemorySource:
		// Older approvals used the same manual source as text the person typed.
		if source.ID == "manual:"+entryID && isMemoryProposalEntry(entryID) {
			return "bot"
		}
	case ApprovedBotMemorySource:
		return "bot"
	}
	return source.Kind
}

func (entry MemoryEntry) LatestAuthor() string {
	if len(entry.Sources) == 0 {
		return ""
	}
	return MemoryAuthor(entry.ID, entry.Sources[len(entry.Sources)-1])
}

func (entry MemoryEntry) WrittenByPerson() bool {
	return entry.LatestAuthor() == HumanMemorySource
}

func MemoryGroup(author string) string {
	if author == HumanMemorySource {
		return "person_written"
	}
	return "bot_derived"
}

// Notes share the existing entry count, message bytes and name limits. Their
// index uses the registered memory-preview budget; it never includes the body.
func ValidateMemoryContent(entry MemoryEntry) error {
	if entry.Kind == "" {
		if entry.Title != "" || entry.Summary != "" {
			return fail(Invalid, "memory_kind")
		}
		return nil // Preserve legacy short-fact validation and archive semantics.
	}
	if entry.Kind != TopicMemory {
		return fail(Invalid, "memory_kind")
	}
	if entry.Forgotten {
		if entry.Text != "" || entry.Title != "" || entry.Summary != "" {
			return fail(ContextStale, "forgotten_note")
		}
		return nil
	}
	if !utf8.ValidString(entry.Title) || strings.TrimSpace(entry.Title) == "" || utf8.RuneCountInString(entry.Title) > MaxNameRunes || strings.ContainsFunc(entry.Title, unicode.IsControl) {
		return fail(Invalid, "memory_title")
	}
	if err := ValidateMessage(entry.Summary); err != nil {
		return err
	}
	if len(entry.Title)+len(entry.Summary)+len(entry.Text) > MaxMessageBytes {
		return fail(CapacityFull, "memory_note_bytes")
	}
	return ValidateMessage(entry.Text)
}

func MemoryPreview(text string) string {
	runes := []rune(text)
	if len(runes) > MaxMemoryPreviewRunes {
		return string(runes[:MaxMemoryPreviewRunes])
	}
	return text
}

// MemoryIndexEntry is a detached model-facing projection, not an editable body.
func MemoryIndexEntry(entry MemoryEntry) MemoryEntry {
	if entry.Kind == TopicMemory {
		entry.Summary = MemoryPreview(entry.Summary)
		entry.Text = entry.Summary
	}
	return entry
}

func MemoryContextText(entry MemoryEntry) string {
	if entry.Kind != TopicMemory {
		return entry.Text
	}
	index, _ := json.Marshal(struct {
		ID      string `json:"id"`
		Title   string `json:"title"`
		Summary string `json:"summary"`
	}{entry.ID, entry.Title, MemoryPreview(entry.Summary)})
	return "Topic note index: " + string(index)
}
