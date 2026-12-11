package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/jpeg"
	"math"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// The browser bounds, in CSS pixels; TestBrowserArgsSchemaMatchesTheBridge
// keeps them equal to internal/app/browserbridge's.
const (
	browserViewportMin       = 200
	browserViewportMaxWidth  = 3840
	browserViewportMaxHeight = 2160
	browserClickMax          = 16384
)

// browserResultTooLarge refuses a page result that cannot fit in one owned MCP
// frame. The command already ran; nothing was cut to make it fit.
const browserResultTooLarge = "browser_result_too_large"

// browserFrameMargin leaves room for the JSON-RPC envelope around a result.
const browserFrameMargin = 1024

// browserArgsSchema describes browser_command's args; sizes and points are
// CSS pixels, bounded as internal/app/browserbridge bounds them.
func browserArgsSchema() map[string]any {
	px := func(about string, minimum, maximum int) map[string]any {
		return map[string]any{"type": "number", "minimum": minimum, "maximum": maximum, "description": about}
	}
	side := func(about string, maximum int) map[string]any {
		return map[string]any{"type": "integer", "minimum": browserViewportMin, "maximum": maximum, "description": about}
	}
	return map[string]any{"type": "object", "properties": map[string]any{
		"tab":     map[string]any{"type": "integer", "minimum": 1, "description": "A tab listed by browser_status; omit for your current tab."},
		"url":     map[string]any{"type": "string", "description": "open or navigate: the http or https address."},
		"label":   map[string]any{"type": "string", "minLength": 1, "description": "click, fill, select, check, wait or upload: the element's visible text, aria-label, placeholder or title."},
		"x":       px("click: CSS pixels from the viewport's left edge.", 0, browserClickMax),
		"y":       px("click: CSS pixels from the viewport's top edge.", 0, browserClickMax),
		"text":    map[string]any{"type": "string", "description": "type, paste, fill or wait: entered or expected visible text. Empty text clears a field with fill."},
		"key":     map[string]any{"type": "string", "description": "key: Enter, Tab, Backspace, Escape, arrow and page keys, SelectAll, Clear, Copy, Cut, Paste, Undo or Redo. Command/Ctrl editing aliases also work."},
		"within":  map[string]any{"type": "string", "description": "Accessible name of the enclosing form, dialog or section from read."},
		"option":  map[string]any{"type": "string", "description": "select: exact visible name of a dropdown option."},
		"checked": map[string]any{"type": "boolean", "description": "check: desired checkbox, radio or switch state."},
		"paths": map[string]any{
			"type": "array", "minItems": 1, "items": map[string]any{"type": "string", "minLength": 1},
			"description": "upload: explicitly named local file paths inside the Bot's working directory on the daemon machine, relative or absolute.",
		},
		"drop":      map[string]any{"type": "boolean", "description": "upload: true when label identifies a drop zone."},
		"picker":    map[string]any{"type": "boolean", "description": "upload: true to activate a standalone file-picker button you are authorized to click."},
		"direction": map[string]any{"type": "string", "enum": []string{"down", "up"}},
		"mode":      map[string]any{"type": "string", "enum": []string{"mobile", "desktop"}, "description": "viewport: a preset; do not combine with width and height."},
		"width":     side("viewport: CSS pixels.", browserViewportMaxWidth),
		"height":    side("viewport: CSS pixels.", browserViewportMaxHeight),
		"mobile":    map[string]any{"type": "boolean", "description": "viewport with width and height: emulate a phone (mobile user agent and touch)."},
		"touch":     map[string]any{"type": "boolean", "description": "viewport with width and height: emulate touch input."},
	}}
}

// screenshotCaption tells a Bot how the picture's pixels map to the CSS
// pixels its clicks use: scale is image pixels per CSS pixel.
func screenshotCaption(url string, cssWidth, cssHeight float64, data []byte) map[string]any {
	caption := map[string]any{"op": "screenshot", "url": url, "coordinates": "css_px"}
	if cssWidth > 0 && cssHeight > 0 {
		caption["width"], caption["height"] = cssWidth, cssHeight
	}
	if img, err := jpeg.DecodeConfig(bytes.NewReader(data)); err == nil {
		caption["image_width"], caption["image_height"] = img.Width, img.Height
		if cssWidth > 0 {
			caption["scale"] = math.Round(float64(img.Width)/cssWidth*1000) / 1000
		}
	}
	return caption
}

func (s *ownedMCPServer) browserTool(ctx context.Context, name string, arguments json.RawMessage) any {
	tools, ok := s.tools.(app.BrowserTools)
	if !ok {
		return mcpToolResult(map[string]string{"code": string(pa.Unsupported)}, true)
	}
	if name == "browser_status" {
		if mcpDecode(mcpEmpty(arguments), &struct{}{}) != nil {
			return mcpToolResult(map[string]string{"code": string(pa.Invalid)}, true)
		}
		status, err := tools.BrowserStatus(ctx)
		if err != nil {
			return browserFailureResult(err)
		}
		if status.Tabs == nil {
			status.Tabs = []app.BrowserTab{}
		}
		return s.fit(mcpToolResult(status, false))
	}
	var q app.BrowserCommand
	if mcpDecode(arguments, &q) != nil || q.Op == "" {
		return mcpToolResult(map[string]string{"code": string(pa.Invalid)}, true)
	}
	if len(q.Args) == 0 || string(q.Args) == "null" {
		q.Args = nil
	}
	result, err := tools.BrowserCommand(ctx, q)
	if err != nil {
		return browserFailureResult(err)
	}
	if q.Op == "screenshot" {
		var shot struct {
			Data   string  `json:"data"`
			URL    string  `json:"url"`
			Width  float64 `json:"width"`
			Height float64 `json:"height"`
		}
		if json.Unmarshal(result.Value, &shot) != nil || shot.Data == "" {
			return mcpToolResult(map[string]string{"code": "browser_page_error", "message": "the extension returned no image"}, true)
		}
		picture, e := base64.StdEncoding.DecodeString(shot.Data)
		if e != nil {
			return mcpToolResult(map[string]string{"code": "browser_page_error", "message": "the image was not valid base64"}, true)
		}
		caption, _ := json.Marshal(screenshotCaption(shot.URL, shot.Width, shot.Height, picture))
		return s.fit(map[string]any{"isError": false, "content": []any{
			map[string]string{"type": "text", "text": string(caption)},
			map[string]string{"type": "image", "data": shot.Data, "mimeType": "image/jpeg"},
		}})
	}
	value := result.Value
	if len(value) == 0 {
		value = json.RawMessage("null")
	}
	return s.fit(mcpToolResult(map[string]any{"op": q.Op, "value": value}, false))
}

// fit returns the result, or a typed capacity refusal when its encoding would
// exceed the existing owned MCP frame (which would otherwise become unknown).
func (s *ownedMCPServer) fit(result any) any {
	encoded, err := json.Marshal(result)
	if err != nil || len(encoded)+browserFrameMargin > s.limits.FrameBytes {
		return mcpToolResult(map[string]string{"code": browserResultTooLarge}, true)
	}
	return result
}

func browserFailureResult(err error) any {
	var browser *app.BrowserFailure
	if errors.As(err, &browser) {
		out := map[string]string{"code": browser.Code}
		if browser.Field != "" {
			out["field"] = browser.Field
		}
		if browser.Message != "" {
			out["message"] = browser.Message
		}
		return mcpToolResult(out, true)
	}
	return mcpToolResult(map[string]string{"code": string(pa.Code(err))}, true)
}

// questionTool runs the tools a Bot uses to ask or tell the person and to
// review or withdraw its own open questions; none of them can answer one.
func (s *ownedMCPServer) questionTool(ctx context.Context, name string, arguments json.RawMessage) (any, error) {
	switch name {
	case "ask_person":
		tools, ok := s.tools.(app.DecisionTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "decision_tools")
		}
		var q pa.AskPersonRequest
		if mcpDecode(arguments, &q) != nil {
			return nil, refusal(pa.Invalid, "ask_person_arguments")
		}
		offer, err := tools.AskPerson(ctx, q)
		if err != nil {
			return nil, err
		}
		return map[string]any{"question_id": offer.ID, "state": "waiting_for_person"}, nil
	case "request_secret":
		tools, ok := s.tools.(app.SecretHandoffTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "secret_handoff")
		}
		var q pa.RequestSecretInput
		if mcpDecode(arguments, &q) != nil {
			return nil, refusal(pa.Invalid, "request_secret_arguments")
		}
		offer, err := tools.RequestSecret(ctx, q)
		if err != nil {
			return nil, err
		}
		return map[string]any{"handoff_id": offer.ID, "state": "waiting_for_person"}, nil
	case "list_questions":
		tools, ok := s.tools.(app.QuestionTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "decision_tools")
		}
		if mcpDecode(mcpEmpty(arguments), &struct{}{}) != nil {
			return nil, refusal(pa.Invalid, "list_questions_arguments")
		}
		questions, err := tools.ListQuestions(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"questions": questions}, nil
	case "withdraw_question":
		tools, ok := s.tools.(app.QuestionTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "decision_tools")
		}
		var q pa.WithdrawQuestionRequest
		if mcpDecode(arguments, &q) != nil {
			return nil, refusal(pa.Invalid, "withdraw_question_arguments")
		}
		offer, err := tools.WithdrawQuestion(ctx, q)
		if err != nil {
			return nil, err
		}
		return map[string]any{"question_id": offer.ID, "state": "withdrawn"}, nil
	case "notify_person":
		tools, ok := s.tools.(app.PersonNoticeTools)
		if !ok {
			return nil, refusal(pa.Unsupported, "notify_person")
		}
		var q pa.NotifyPersonRequest
		if mcpDecode(arguments, &q) != nil {
			return nil, refusal(pa.Invalid, "notify_person_arguments")
		}
		text, err := pa.NotifyPersonText(q)
		if err != nil {
			return nil, err
		}
		if err = tools.NotifyPerson(ctx, pa.NotifyPersonID(text), text); err != nil {
			return nil, err
		}
		return map[string]string{"state": "delivered"}, nil
	}
	return nil, refusal(pa.Invalid, "mcp_tool")
}
