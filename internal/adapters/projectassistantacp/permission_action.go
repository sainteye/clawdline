package projectassistantacp

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (c *Client) handlePermission(f frame) error {
	var p struct {
		SessionID string          `json:"sessionId"`
		ToolCall  json.RawMessage `json:"toolCall"`
		Meta      json.RawMessage `json:"_meta"`
		Options   []struct {
			OptionID string                  `json:"optionId"`
			Name     string                  `json:"name"`
			Kind     pa.PermissionOptionKind `json:"kind"`
		} `json:"options"`
	}
	if len(f.ID) == 0 || json.Unmarshal(f.Params, &p) != nil || p.SessionID != c.SessionID() {
		return refusal(pa.Invalid, "permission_request")
	}
	id := string(f.ID)
	e := c.event("permission-" + id)
	c.mu.Lock()
	sealed := c.perms.sealed || c.session.failure != nil
	deadline := c.turn.promptDeadline
	c.mu.Unlock()
	if sealed {
		return c.write(c.life.ctx, frame{ID: f.ID, Result: raw(map[string]any{"outcome": map[string]string{"outcome": "cancelled"}})})
	}
	if e.TurnID == "" {
		return refusal(pa.StaleGeneration, "permission_turn")
	}
	readOnly := c.readOnly != nil && c.readOnly(f.Params)
	offer := pa.PermissionOffer{ID: "native-" + e.TurnID + "-" + id, Fence: c.fence, TurnID: e.TurnID, NativeRequestID: id, ExpiresAt: deadline, State: pa.PermissionPending, Action: permissionAction(f.Params)}
	var tool struct {
		ID string `json:"toolCallId"`
	}
	var meta struct {
		MCPToolApproval bool `json:"is_mcp_tool_approval"`
	}
	if c.agent == pa.Codex && offer.Action != nil && offer.Action.ToolKind == "execute" {
		_ = json.Unmarshal(p.ToolCall, &tool)
		_ = json.Unmarshal(p.Meta, &meta)
	}
	options := make(map[string]pa.PermissionOption)
	for _, option := range p.Options {
		o := pa.PermissionOption{ID: option.OptionID, Label: option.Name, Kind: option.Kind, Allow: option.Kind == pa.AllowOnce || option.Kind == pa.AllowAlways, ReadOnly: readOnly}
		if o.ID == "" {
			return refusal(pa.Invalid, "permission_option")
		}
		offer.Options = append(offer.Options, o)
		options[o.ID] = o
	}
	c.mu.Lock()
	if c.perms.sealed || c.session.failure != nil || c.turn.id != e.TurnID {
		c.mu.Unlock()
		return c.write(c.life.ctx, frame{ID: f.ID, Result: raw(map[string]any{"outcome": map[string]string{"outcome": "cancelled"}})})
	}
	if _, exists := c.perms.pending[id]; exists {
		c.mu.Unlock()
		return nil
	}
	prior := c.turn.traceTools[tool.ID]
	if tool.ID != "" && (prior.Status == "in_progress" || prior.Status == "pending") && prior.Approval.mcp == meta.MCPToolApproval {
		prior.Approval.fill(offer.Action)
	}
	c.perms.pending[id] = nativePermission{turnID: e.TurnID, id: append(json.RawMessage(nil), f.ID...), options: options}
	c.mu.Unlock()
	e.Permission = &offer
	err := c.sink(c.life.ctx, e)
	if handled, writeErr := c.cancelReadOnlyPermission(id, f.ID, err); handled {
		return writeErr
	}
	return err
}

// permissionAction reads what a native permission request asks to do, so the
// card can say it before the person answers, as Codync's card does (title by
// tool kind, the command or input, and file diffs). It reads the ACP
// toolCall: title, kind, rawInput and diff content. It is display text only:
// nothing here authorizes, and a request whose toolCall cannot be read still
// becomes an offer, with no action shown.
func permissionAction(params json.RawMessage) *pa.PermissionAction {
	var p struct {
		ToolCall struct {
			Title    string          `json:"title"`
			Kind     string          `json:"kind"`
			RawInput json.RawMessage `json:"rawInput"`
			Content  []struct {
				Type    string `json:"type"`
				Path    string `json:"path"`
				OldText string `json:"oldText"`
				NewText string `json:"newText"`
				Content struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"content"`
		} `json:"toolCall"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil
	}
	t := p.ToolCall
	a := &pa.PermissionAction{Title: t.Title, ToolKind: t.Kind, Detail: inputDetail(t.RawInput), Diffs: []pa.PermissionDiff{}}
	var text []string
	for _, block := range t.Content {
		switch {
		case block.Type == "diff" && block.Path != "":
			a.Diffs = append(a.Diffs, pa.PermissionDiff{Path: block.Path, OldText: block.OldText, NewText: block.NewText})
		case block.Type == "content" && block.Content.Type == "text" && block.Content.Text != "":
			text = append(text, block.Content.Text)
		}
	}
	if a.Detail == "" {
		a.Detail = strings.Join(text, "\n")
	}
	if a.Title == "" && a.ToolKind == "" && a.Detail == "" && len(a.Diffs) == 0 {
		return nil
	}
	shorten(a, capacity.MaximumBotPermissionActionBytes)
	return a
}

// inputDetail is the part of a tool's input a person reads first: a shell
// command, a plan, a URL, a path, else the input itself as compact JSON.
func inputDetail(raw json.RawMessage) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) == nil {
		for _, name := range []string{"command", "cmd", "plan", "url", "file_path", "path", "pattern", "query"} {
			value, ok := fields[name]
			if !ok {
				continue
			}
			var s string
			if json.Unmarshal(value, &s) == nil && s != "" {
				return s
			}
			var parts []string
			if json.Unmarshal(value, &parts) == nil && len(parts) > 0 {
				return strings.Join(parts, " ")
			}
		}
	}
	return compactPermissionInput(raw)
}

func compactPermissionInput(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return ""
	}
	return string(b)
}

// Codex ACP 2.6.0 puts a correlated MCP approval's tool and arguments on
// tool_call. Keep bounded review input from that frame apart from tool output.
type codexApprovalReview struct {
	title, detail  string
	mcp, shortened bool
}

func codexToolApprovalReview(u nativeTraceUpdate) codexApprovalReview {
	var input struct {
		Command   string          `json:"command"`
		Server    string          `json:"server"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if u.Kind != "execute" || json.Unmarshal(u.RawInput, &input) != nil {
		return codexApprovalReview{}
	}
	mcp := input.Server != "" && input.Tool != ""
	if !mcp && strings.TrimSpace(input.Command) == "" {
		return codexApprovalReview{}
	}
	action := pa.PermissionAction{Detail: input.Command}
	if mcp {
		action.Title = "mcp." + input.Server + "." + input.Tool
		action.Detail = compactPermissionInput(input.Arguments)
	}
	shorten(&action, capacity.MaximumBotPermissionActionBytes)
	return codexApprovalReview{title: action.Title, detail: action.Detail, mcp: mcp, shortened: action.Shortened}
}

func (r codexApprovalReview) fill(action *pa.PermissionAction) {
	addTitle := r.title != "" && strings.TrimSpace(action.Title) == ""
	addDetail := r.detail != "" && strings.TrimSpace(action.Detail) == ""
	if !addTitle && !addDetail {
		return
	}
	if addTitle {
		action.Title = r.title
	}
	if addDetail {
		action.Detail = r.detail
	}
	action.Shortened = action.Shortened || r.shortened
	shorten(action, capacity.MaximumBotPermissionActionBytes)
}

// shorten keeps the whole action within limit bytes: the title and detail
// first, then each diff in order. Anything cut is marked so the card can say
// it is not the whole change.
func shorten(a *pa.PermissionAction, limit int) {
	left := limit
	take := func(s string, most int) string {
		if most < 0 {
			most = 0
		}
		if len(s) <= most {
			return s
		}
		a.Shortened = true
		cut := most
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		return s[:cut]
	}
	a.Title = take(a.Title, min(left, 512))
	left -= len(a.Title)
	a.ToolKind = take(a.ToolKind, min(left, 64))
	left -= len(a.ToolKind)
	a.Detail = take(a.Detail, min(left, limit/4))
	left -= len(a.Detail)
	kept := a.Diffs[:0]
	for _, d := range a.Diffs {
		if left <= 0 {
			a.Shortened = true
			break
		}
		d.Path = take(d.Path, min(left, 1024))
		left -= len(d.Path)
		d.OldText = take(d.OldText, left/2)
		left -= len(d.OldText)
		d.NewText = take(d.NewText, left)
		left -= len(d.NewText)
		kept = append(kept, d)
	}
	a.Diffs = kept
}
