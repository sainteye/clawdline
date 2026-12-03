package projectassistantacp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/computer"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// computerResultTooLarge answers a computer result that would not fit the
// owned MCP frame. The action already ran; nothing was cut to make it fit.
const computerResultTooLarge = "computer_result_too_large"

// hostBound reports a tool whose result the Host shapes itself, including
// typed refusal codes, instead of the generic tool path.
func hostBound(name string) bool {
	switch name {
	case "browser_status", "browser_command", "computer_status", "computer_call", "computer_request_takeover":
		return true
	}
	return false
}

func (s *ownedMCPServer) hostBoundTool(ctx context.Context, name string, arguments json.RawMessage) any {
	if name == "browser_status" || name == "browser_command" {
		return s.browserTool(ctx, name, arguments)
	}
	return s.computerTool(ctx, name, arguments)
}

// hostBoundTools are the charter tools and, when this turn may drive the
// computer, the three computer tools.
func (s *ownedMCPServer) hostBoundTools(ctx context.Context) []any {
	list := s.charterTools(ctx)
	if _, ok := s.tools.(app.ComputerTools); ok {
		list = append(list, mcpComputerTools()...)
	}
	return list
}

const computerCallDescription = "Run one computer tool on this machine's desktop, in the apps the person allowed for you. " +
	"Before the first call of a task, tell the person in the conversation what you want to do on their computer, in which app and why, and end your turn; call this only after they agree, even when they requested the task, because the call raises an approval request on their machine. Ask again for a new task. " +
	"Work in the background: read list_apps, list_windows and get_window_state first, and act on an element_token from the latest window state rather than on pixels. " +
	"If get_window_state answers computer_result_too_large, call it again with include_screenshot false or a smaller max_elements. " +
	"Never type a password, code or card number: call computer_request_takeover for a sign-in, CAPTCHA, payment or any confirmation with consequences, and end your turn. " +
	"A refusal keeps its code: computer_disabled means the person has not allowed computer control for you; computer_person_controlling means the person took over, so wait; " +
	"computer_stopped means the person stopped computer control; computer_app_not_allowed means that app is not on your allowlist; computer_busy names who holds the computer, so retry later. " +
	"After computer_timeout the action may have happened: read the window state before repeating it."

func mcpComputerTools() []any {
	tool := func(name, description string, properties map[string]any, required ...string) any {
		if required == nil {
			required = []string{}
		}
		return map[string]any{"name": name, "description": description, "inputSchema": map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}}
	}
	return []any{
		tool("computer_status", "Read whether computer control is on for this machine and for you, the driver's readiness, who holds the computer, whether the person took over or stopped it, and which apps you may use.", map[string]any{}),
		tool("computer_call", computerCallDescription, map[string]any{
			"tool": map[string]any{"type": "string", "enum": computer.AllowedTools},
			"args": map[string]any{"type": "object", "description": "The tool's own arguments, such as app_id, window_id, element_token, text or keys."},
		}, "tool"),
		tool("computer_request_takeover", "Release the computer at once and ask the person to take over from the Computer panel, for a sign-in, CAPTCHA, payment or high-risk confirmation. The reason is shown to them: keep secrets out of it. End your turn after calling it.", map[string]any{
			"reason": map[string]any{"type": "string", "minLength": 1, "maxLength": 300},
			"app":    map[string]any{"type": "string", "maxLength": 120},
		}, "reason"),
	}
}

func (s *ownedMCPServer) computerTool(ctx context.Context, name string, arguments json.RawMessage) any {
	tools, ok := s.tools.(app.ComputerTools)
	if !ok {
		return mcpToolResult(map[string]string{"code": string(pa.Unsupported)}, true)
	}
	switch name {
	case "computer_status":
		if mcpDecode(mcpEmpty(arguments), &struct{}{}) != nil {
			return mcpToolResult(map[string]string{"code": string(pa.Invalid)}, true)
		}
		status, err := tools.ComputerStatus(ctx)
		if err != nil {
			return computerFailureResult(err)
		}
		if status.AllowedApps == nil {
			status.AllowedApps = []string{}
		}
		return s.fitComputer(mcpToolResult(status, false))
	case "computer_request_takeover":
		var q app.ComputerTakeoverRequest
		if mcpDecode(arguments, &q) != nil || q.Reason == "" {
			return mcpToolResult(map[string]string{"code": string(pa.Invalid)}, true)
		}
		result, err := tools.ComputerRequestTakeover(ctx, q)
		if err != nil {
			return mcpToolResult(map[string]any{"code": computerCode(err), "released": result.Released}, true)
		}
		return mcpToolResult(result, false)
	}
	var q app.ComputerCall
	if mcpDecode(arguments, &q) != nil || q.Tool == "" {
		return mcpToolResult(map[string]string{"code": string(computer.CodeBadRequest)}, true)
	}
	if len(q.Args) == 0 || string(q.Args) == "null" {
		q.Args = nil
	}
	result, err := tools.ComputerCall(ctx, q)
	if err != nil {
		return computerFailureResult(err)
	}
	return s.fitComputer(computerCallResult(q.Tool, result))
}

// computerCallResult shapes a driver answer. A private input tool answers
// only that it ran: its text, keys or value never return to the trace.
func computerCallResult(tool string, result app.ComputerResult) any {
	if computer.IsPrivateInput(tool) {
		return mcpToolResult(map[string]any{"tool": tool, "done": true, "lock_epoch": result.LockEpoch}, false)
	}
	value := result.Result
	if len(value) == 0 {
		value = json.RawMessage("null")
	}
	summary := map[string]any{"tool": tool, "result": value, "lock_epoch": result.LockEpoch}
	if len(result.Image) == 0 {
		return mcpToolResult(summary, false)
	}
	summary["width"], summary["height"] = result.Width, result.Height
	caption, _ := json.Marshal(summary)
	return map[string]any{"isError": false, "content": []any{
		map[string]string{"type": "text", "text": string(caption)},
		map[string]string{"type": "image", "data": base64.StdEncoding.EncodeToString(result.Image), "mimeType": http.DetectContentType(result.Image)},
	}}
}

func (s *ownedMCPServer) fitComputer(result any) any {
	encoded, err := json.Marshal(result)
	if err != nil || len(encoded)+browserFrameMargin > s.limits.FrameBytes {
		return mcpToolResult(map[string]string{"code": computerResultTooLarge}, true)
	}
	return result
}

func computerCode(err error) string {
	var f *app.ComputerFailure
	if errors.As(err, &f) {
		return f.Code
	}
	if code := computer.CodeOf(err); code != "" {
		return string(code)
	}
	return string(pa.Code(err))
}

func computerFailureResult(err error) any {
	var f *app.ComputerFailure
	if errors.As(err, &f) {
		out := map[string]any{"code": f.Code}
		if f.Message != "" {
			out["message"] = f.Message
		}
		if f.HolderName != "" {
			out["holder_name"] = f.HolderName
		}
		if f.RetryAfterSeconds > 0 {
			out["retry_after_seconds"] = f.RetryAfterSeconds
		}
		return mcpToolResult(out, true)
	}
	return mcpToolResult(map[string]string{"code": computerCode(err)}, true)
}
