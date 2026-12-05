package projectassistantacp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/sainteye/clawdline/docs/user"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type dispatchWorkArgs struct {
	ID                   string   `json:"idempotency_key"`
	Title                string   `json:"title"`
	Brief                string   `json:"brief"`
	Claims               []string `json:"claims"`
	Project              string   `json:"project"`
	Persona              string   `json:"persona"`
	BoardItemID          string   `json:"board_item_id"`
	ContinueOnCompletion bool     `json:"continue_on_completion"`
	AutoClose            *bool    `json:"auto_close"`
	Kind                 string   `json:"kind"`
	Agent                string   `json:"agent"`
	Model                string   `json:"model"`
	Effort               string   `json:"effort"`
	Mode                 string   `json:"mode"`
}

// decodeDispatchWork reads dispatch_work's arguments once and carries the
// dispatch choice on the context, as the host reads it.
func decodeDispatchWork(ctx context.Context, arguments []byte) (dispatchWorkArgs, context.Context, error) {
	var q dispatchWorkArgs
	if mcpDecode(arguments, &q) != nil {
		return q, ctx, refusal(pa.Invalid, "mcp_dispatch")
	}
	q.Mode = dispatchMode(q.Mode)
	if q.AutoClose != nil && *q.AutoClose {
		q.AutoClose = nil
	}
	ctx = pa.WithDispatchChoice(ctx, pa.DispatchChoice{Kind: q.Kind, Agent: q.Agent, Model: q.Model, Effort: q.Effort, Mode: q.Mode, AutoClose: q.AutoClose})
	ctx = pa.WithDispatchKindRequired(ctx)
	if q.ID == "" || q.Brief == "" || q.Claims == nil {
		return q, ctx, refusal(pa.Invalid, "mcp_dispatch")
	}
	return q, ctx, checkDispatchMode(q.Mode, q.ContinueOnCompletion)
}

// dispatchMode maps dispatch_work's mode argument to DispatchChoice.Mode:
// "child" is the default and stored as empty, so child hashes are unchanged.
func dispatchMode(mode string) string {
	if mode == "child" {
		return ""
	}
	return mode
}

// checkDispatchMode admits only a child or a Root, and a Root reports through
// its own delivery rather than a completion turn.
func checkDispatchMode(mode string, continueOnCompletion bool) error {
	if mode != "" && mode != pa.DispatchModeRoot || mode == pa.DispatchModeRoot && continueOnCompletion {
		return refusal(pa.Invalid, "dispatch_mode")
	}
	return nil
}

func (s *ownedMCPServer) dispatchWorkTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	q, ctx, err := decodeDispatchWork(ctx, arguments)
	if err != nil {
		return nil, err
	}
	if q.ContinueOnCompletion {
		tools, ok := s.tools.(app.CompletionDispatchTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "continue_on_completion")
		}
		link, err := tools.DispatchWithCompletion(ctx, q.ID, q.Title, q.Brief, q.Claims, q.Project, q.Persona, q.BoardItemID)
		if err != nil {
			return nil, err
		}
		return struct {
			pa.WorkLink
			Persona              string `json:"persona,omitempty"`
			ContinueOnCompletion bool   `json:"continue_on_completion"`
		}{link, q.Persona, true}, nil
	}
	if q.BoardItemID != "" {
		tools, ok := s.tools.(app.BoardDispatchTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "board_item_id")
		}
		link, err := tools.DispatchWithBoard(ctx, q.ID, q.Title, q.Brief, q.Claims, q.Project, q.Persona, q.BoardItemID)
		if err != nil {
			return nil, err
		}
		return struct {
			pa.WorkLink
			Persona string `json:"persona,omitempty"`
		}{link, q.Persona}, nil
	}
	if q.Persona != "" {
		// Admission is the broker's; this only carries the id there.
		tools, ok := s.tools.(app.PersonaDispatchTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "persona")
		}
		link, err := tools.DispatchWithPersona(ctx, q.ID, q.Title, q.Brief, q.Claims, q.Project, q.Persona)
		if err != nil {
			return nil, err
		}
		return struct {
			pa.WorkLink
			Persona string `json:"persona"`
		}{link, q.Persona}, nil
	}
	if q.Project != "" {
		if strings.TrimSpace(q.Project) == "" {
			return nil, refusal(pa.Invalid, "dispatch_project")
		}
		tools, ok := s.tools.(app.ProjectDispatchTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "dispatch_project")
		}
		return tools.DispatchToProject(ctx, q.ID, q.Title, q.Brief, q.Claims, q.Project)
	}
	return s.tools.Dispatch(ctx, q.ID, q.Title, q.Brief, q.Claims)
}

func backgroundWorkResult(task pa.BackgroundTask) map[string]string {
	result := map[string]string{"item_id": task.ID, "status": "waiting"}
	if task.ExchangeID != "" {
		result["exchange_id"] = task.ExchangeID
		result["exchange_outcome"] = string(pa.ExchangeWorking)
	}
	return result
}

func mcpBackgroundTool() map[string]any {
	return map[string]any{
		"name":        "add_work",
		"description": "Put long research or analysis in this Bot's background queue so the chat can keep answering. The task starts separately after this turn and reports back. Put everything the worker needs in its brief. Reuse the same idempotency key after an uncertain response. For repository changes that require a worktree or a commit, use dispatch_work. An exchange_outcome of working means the other Bot is still waiting for your final reply.",
		"inputSchema": map[string]any{
			"type": "object", "additionalProperties": false,
			"properties": map[string]any{
				"idempotency_key": map[string]string{"type": "string"},
				"title":           map[string]string{"type": "string"},
				"brief":           map[string]string{"type": "string"},
			},
			"required": []string{"idempotency_key", "title", "brief"},
		},
	}
}

func (s *ownedMCPServer) addWorkTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	var q struct {
		ID    string `json:"idempotency_key"`
		Title string `json:"title"`
		Brief string `json:"brief"`
	}
	if mcpDecode(arguments, &q) != nil || q.ID == "" {
		return nil, refusal(pa.Invalid, "mcp_background")
	}
	tools, ok := s.tools.(app.BackgroundTools)
	if !ok || !tools.BackgroundAvailable() {
		return nil, refusal(pa.ScopeDenied, "background_origin")
	}
	task, err := tools.AddBackgroundWork(ctx, q.ID, q.Title, q.Brief)
	if err != nil {
		return nil, err
	}
	return backgroundWorkResult(task), nil
}

func (s *ownedMCPServer) sendMessageTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	var q struct {
		ID   string `json:"idempotency_key"`
		Text string `json:"text"`
	}
	if mcpDecode(arguments, &q) != nil || q.ID == "" || pa.ValidateMessage(q.Text) != nil {
		return nil, refusal(pa.Invalid, "mcp_message")
	}
	if err := s.tools.SendMessage(ctx, q.ID, q.Text); err != nil {
		return nil, err
	}
	return map[string]string{"state": "delivered", "idempotency_key": q.ID}, nil
}

func (s *ownedMCPServer) outputTool(ctx context.Context, name string, arguments json.RawMessage) (any, error) {
	var q struct {
		ID       string `json:"idempotency_key"`
		Path     string `json:"path"`
		Name     string `json:"name"`
		Title    string `json:"title"`
		Artifact string `json:"artifact"`
		Notify   *bool  `json:"notify"`
	}
	if mcpDecode(arguments, &q) != nil || q.ID == "" || q.Path == "" || name == "send_file" && (q.Title != "" || q.Artifact != "" || q.Notify != nil) || name == "publish_artifact" && q.Name != "" {
		return nil, refusal(pa.Invalid, "mcp_output")
	}
	tools, ok := s.tools.(app.OutputTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "mcp_output")
	}
	return tools.PublishOutput(ctx, q.ID, app.OutputRequest{Path: q.Path, Name: q.Name, Title: q.Title, Artifact: q.Artifact, Notify: q.Notify, HTML: name == "publish_artifact"})
}

func (s *ownedMCPServer) listArtifactsTool(ctx context.Context, arguments json.RawMessage) (any, error) {
	if mcpDecode(mcpEmpty(arguments), &struct{}{}) != nil {
		return nil, refusal(pa.Invalid, "mcp_artifacts")
	}
	tools, ok := s.tools.(app.OutputTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "mcp_output")
	}
	return tools.ListArtifacts(ctx)
}

func (s *ownedMCPServer) readWebhookGuideTool(_ context.Context, arguments json.RawMessage) (any, error) {
	var q struct {
		Lang string `json:"lang"`
	}
	if mcpDecode(mcpEmpty(arguments), &q) != nil || (q.Lang != "" && q.Lang != "en" && q.Lang != "zh-Hant") {
		return nil, refusal(pa.Invalid, "webhook_guide_language")
	}
	return map[string]string{"markdown": userguide.BotWebhook(q.Lang)}, nil
}

var routineActionMap = map[string]string{
	"follow_up":              "follow_up",
	"cancel_follow_up":       "cancel_follow_up",
	"routine_hook":           "hook",
	"routine_webhook_status": "webhook_status",
	"rotate_routine_hook":    "rotate_hook",
	"save_progress":          "save_progress",
	"read_progress":          "read_progress",
	"list_routines":          "list",
	"save_routine":           "save",
	"enable_routine":         "enable",
	"delete_routine":         "delete",
	"test_run_routine":       "test",
}

func (s *ownedMCPServer) routineTool(ctx context.Context, name string, arguments json.RawMessage) (any, error) {
	tools, ok := s.tools.(app.RoutineTools)
	if !ok {
		return nil, refusal(pa.Unsupported, "routine_tools")
	}
	var q app.RoutineRequest
	if mcpDecode(mcpEmpty(arguments), &q) != nil {
		return nil, refusal(pa.Invalid, "routine_arguments")
	}
	if name == "save_progress" {
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(arguments, &fields)
		if q.ID == "" || len(fields["content"]) == 0 || bytes.Equal(bytes.TrimSpace(fields["content"]), []byte("null")) {
			return nil, refusal(pa.Invalid, "routine_progress_content")
		}
	}
	q.Action = routineActionMap[name]
	return tools.Routines(ctx, q)
}
