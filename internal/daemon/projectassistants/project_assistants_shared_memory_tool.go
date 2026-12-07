package projectassistants

import (
	"context"
	"slices"
	"strings"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (s *hostRuntime) manageSharedMemory(ctx context.Context, q app.SharedMemoryRequest) (app.SharedMemoryView, error) {
	var empty app.SharedMemoryView
	store := s.botHTTP().projectAssistantSharedSettings()
	current, err := store.Load()
	if err != nil {
		return empty, err
	}
	view := func(doc pa.SharedSettings) app.SharedMemoryView {
		return app.SharedMemoryView{Version: doc.Version, Memory: doc.Memory, ReplyLanguage: *doc.ReplyLanguage}
	}
	if q.Action == "read" {
		if q.ExpectedVersion != nil || q.ID != "" || q.Text != "" || q.Scope != nil || q.ReplyLanguage != nil {
			return empty, paHTTPFailure(pa.Invalid, "shared_memory_arguments")
		}
		return view(current), nil
	}
	if q.ExpectedVersion == nil {
		return empty, paHTTPFailure(pa.Invalid, "expected_version")
	}
	if current.Version != *q.ExpectedVersion {
		return empty, paHTTPFailure(pa.StaleVersion, "shared_settings")
	}
	switch q.Action {
	case "save":
		if q.ID == "" || strings.TrimSpace(q.Text) == "" || q.ReplyLanguage != nil {
			return empty, paHTTPFailure(pa.Invalid, "shared_memory_entry")
		}
		i := slices.IndexFunc(current.Memory, func(entry pa.SharedMemoryEntry) bool { return entry.ID == q.ID })
		if i < 0 {
			current.Memory = append(current.Memory, pa.SharedMemoryEntry{ID: q.ID, Scope: pa.SharedScope{All: true}})
			i = len(current.Memory) - 1
		}
		current.Memory[i].Text = strings.TrimSpace(q.Text)
		if q.Scope != nil {
			current.Memory[i].Scope = *q.Scope
		}
	case "delete":
		if q.ID == "" || q.Text != "" || q.Scope != nil || q.ReplyLanguage != nil {
			return empty, paHTTPFailure(pa.Invalid, "shared_memory_entry")
		}
		i := slices.IndexFunc(current.Memory, func(entry pa.SharedMemoryEntry) bool { return entry.ID == q.ID })
		if i < 0 {
			return empty, paHTTPFailure(pa.NotFound, "shared_memory_entry")
		}
		current.Memory = slices.Delete(current.Memory, i, i+1)
	case "set_reply_language":
		if q.ID != "" || q.Text != "" || q.Scope != nil || q.ReplyLanguage == nil {
			return empty, paHTTPFailure(pa.Invalid, "reply_language")
		}
		current.ReplyLanguage = q.ReplyLanguage
	default:
		return empty, paHTTPFailure(pa.Invalid, "shared_memory_action")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	saved, err := store.Save(*q.ExpectedVersion, current)
	if err != nil {
		return empty, err
	}
	return view(saved), nil
}
