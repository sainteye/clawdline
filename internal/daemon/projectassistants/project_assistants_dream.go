package projectassistants

import (
	"context"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/planner"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// projectAssistantDream runs a Bot memory dream on the Bot's own agent:
// Claude Code on Haiku, Codex on its small model, with no tools.
func projectAssistantDream(ctx context.Context, agent pa.Agent, system, material, schema string) ([]byte, error) {
	assistant := "codex"
	if agent == pa.ClaudeCode {
		assistant = "claude"
	}
	return planner.New().Dream(ctx, assistant, system, material, schema)
}

// undoDream reverses one kept dream run for the person (POST
// /v1/project-assistants/{bot}/memory/dream-undo).
func (h *projectAssistantHTTP) undoDream(ctx context.Context, w http.ResponseWriter, r *http.Request, route paHTTPRoute, s *app.Service) (any, error) {
	request, err := paDecodeHTTP[contract.ProjectAssistantDreamUndoRequest](w, r)
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, request.Command, pa.MemorySaveOperation)
	if err != nil {
		return nil, err
	}
	return paHTTPMemory(s.UndoDream(ctx, command, request.DreamID))
}
