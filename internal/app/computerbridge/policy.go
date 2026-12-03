package computerbridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

// The fields each tool accepts, named as cua-driver v0.34.0 names them
// (packaging/cua-driver/cua_tools.json). Deliberately absent everywhere:
// session (assigned here), pid (injected from the server-bound window),
// target (a second, unverified selector), screenshot_out_file and
// debug_image_out (files), and launch_app's raw launch inputs.
var (
	// Each tool's selectors are only those its schema declares: cua-driver
	// rejects any other property (additionalProperties: false).
	targetFields = []string{"window_id", "element_token", "scope", "delivery_mode"}
	pointFields  = []string{"x", "y"}
	toolFields   = map[string][]string{
		computer.ToolListApps:    {},
		computer.ToolListWindows: {"on_screen_only"},
		computer.ToolGetWindowState: {"window_id", "capture_mode", "include_accessibility_tree",
			"include_screenshot", "max_depth", "max_dimension", "max_elements", "max_image_dimension", "query", "timeout_ms"},
		computer.ToolGetDesktopState: {"max_image_dimension"},
		computer.ToolZoom:            {"window_id", "x1", "y1", "x2", "y2"},
		computer.ToolLaunchApp:       {"app_id", "delivery_mode"},
		computer.ToolClick:           fields(targetFields, pointFields, "capture_id", "button", "count", "modifier"),
		computer.ToolDoubleClick:     fields([]string{"window_id", "element_token", "delivery_mode"}, pointFields),
		computer.ToolRightClick:      fields([]string{"window_id", "element_token", "delivery_mode"}, pointFields, "modifier"),
		computer.ToolDrag:            fields([]string{"window_id", "scope", "delivery_mode"}, nil, "from_x", "from_y", "to_x", "to_y", "button", "duration_ms", "modifier", "steps"),
		computer.ToolScroll:          fields(targetFields, pointFields, "amount", "by", "direction"),
		computer.ToolTypeText:        fields(targetFields, nil, "text", "delay_ms"),
		computer.ToolPressKey:        fields(targetFields, nil, "key", "modifiers"),
		computer.ToolHotkey:          fields(targetFields, nil, "keys"),
		computer.ToolSetValue:        {"window_id", "element_token", "value"},
		computer.ToolInvokeMenu:      {"window_id", "path"},
	}
	// stringFields must be JSON strings when present: a number or an object
	// that a lenient decoder reads as "" would skip the binding check.
	stringFields = []string{"scope", "delivery_mode", "element_token", "capture_id", "app_id"}
)

func fields(a, b []string, more ...string) []string {
	return append(append(append([]string{}, a...), b...), more...)
}

func badRequest(format string, a ...any) error {
	return computer.Refuse(computer.CodeBadRequest, fmt.Sprintf(format, a...))
}

// parseArgs is the closed per-tool argument check: unknown fields, a
// caller-supplied session, screenshot files and raw launch paths are refused.
func parseArgs(tool string, raw json.RawMessage, allowForeground bool) (map[string]json.RawMessage, error) {
	if len(raw) > MaxArgBytes {
		return nil, badRequest("arguments exceed %d bytes", MaxArgBytes)
	}
	args := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, badRequest("arguments are not a JSON object")
		}
	}
	allowed := map[string]bool{}
	for _, f := range toolFields[tool] {
		allowed[f] = true
	}
	for k := range args {
		switch {
		case k == "session":
			return nil, badRequest("session is assigned by Clawdline, not the caller")
		case k == "screenshot_out_file":
			return nil, badRequest("screenshot_out_file is not allowed")
		case k == "pid":
			return nil, badRequest("pid is taken from the window Clawdline bound, not the caller")
		case k == "launch_path" || k == "args":
			return nil, badRequest("%s is not allowed; launch an app by its app_id", k)
		case !allowed[k]:
			return nil, badRequest("unknown field %q for %s", k, tool)
		}
	}
	for _, k := range stringFields {
		if raw, ok := args[k]; ok {
			var v string
			if json.Unmarshal(raw, &v) != nil {
				return nil, badRequest("%s must be a string", k)
			}
		}
	}
	if raw, ok := args["window_id"]; ok {
		id, err := windowID(raw)
		if err != nil {
			return nil, err
		}
		args["window_id"], _ = json.Marshal(id)
	}
	if err := oneSelector(args); err != nil {
		return nil, err
	}
	if mode := str(args, "delivery_mode"); mode == "foreground" && !allowForeground {
		return nil, computer.Refuse(computer.CodeForegroundNotAllowed, "foreground delivery is not allowed")
	} else if mode != "" && mode != "foreground" && mode != "background" {
		return nil, badRequest("delivery_mode must be background or foreground")
	}
	return args, nil
}

// windowID reads a window id as cua-driver reports it (a positive integer)
// or as Clawdline hands it back (a non-empty string), canonically a string.
func windowID(raw json.RawMessage) (string, error) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if s == "" {
			return "", badRequest("window_id is empty")
		}
		return s, nil
	}
	var n json.Number
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&n) == nil {
		if i, err := strconv.ParseInt(n.String(), 10, 64); err == nil && i > 0 {
			return strconv.FormatInt(i, 10), nil
		}
	}
	return "", badRequest("window_id must be a positive integer or a non-empty string")
}

// oneSelector refuses a call naming more than one target selector, so the
// driver can never honour a second one the binding did not check.
func oneSelector(args map[string]json.RawMessage) error {
	n := 0
	for _, k := range []string{"element_token", "capture_id", "window_id"} {
		if _, ok := args[k]; ok {
			n++
		}
	}
	if n > 1 {
		return badRequest("name one target: element_token, capture_id or window_id")
	}
	return nil
}

func str(args map[string]json.RawMessage, key string) string {
	var s string
	if raw, ok := args[key]; ok {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

// gateLocked is the admission check, run before and again after waiting for
// the lock. The order is the order of authority: a stop beats everything.
func (b *Bridge) gateLocked(actor computer.Actor, tool string) error {
	s := b.settings
	if s.Stopped || b.stateError {
		return computer.Refuse(computer.CodeStopped, "computer control is stopped")
	}
	if !s.Enabled {
		return computer.Refuse(computer.CodeDisabled, "computer control is off")
	}
	if s.GrantExpiresAt != nil && !b.opts.Now().Before(*s.GrantExpiresAt) {
		return computer.Refuse(computer.CodeGrantExpired, "the computer control grant has expired")
	}
	if h := b.human; h != nil {
		if !b.opts.Now().Before(h.LeaseExpiresAt) {
			b.human = nil
			b.advanceControlLocked()
		} else if !computer.IsMetadataOnly(tool) {
			return computer.Refuse(computer.CodePersonControlling, "a person is controlling the computer")
		}
	}
	if actor.Kind == computer.ActorBot {
		p, ok := b.botPolicy(actor.ID)
		if !ok || !p.Enabled {
			return computer.Refuse(computer.CodeDisabled, "computer control is off for this Bot")
		}
	}
	if !computer.IsReadOnly(tool) {
		if b.quarantined {
			return computer.Refuse(computer.CodeDriverQuarantined, "the driver is quarantined after an action with unknown outcome")
		}
		if !b.audit.healthy() {
			return computer.Refuse(computer.CodeAuditUnavailable, "the audit cannot be written")
		}
	}
	return nil
}

func (b *Bridge) botPolicy(id string) (computer.BotPolicy, bool) {
	if b.opts.BotPolicy == nil {
		return computer.BotPolicy{}, false
	}
	return b.opts.BotPolicy(id)
}

// effectiveApps is the allowlist that binds this actor; restricted false
// means every app is allowed.
func (b *Bridge) effectiveAppsLocked(actor computer.Actor) (apps map[string]bool, restricted bool) {
	s := b.settings
	var bot []string
	if actor.Kind == computer.ActorBot {
		p, _ := b.botPolicy(actor.ID)
		bot = p.AllowedApps
	}
	if s.AppPolicyMode == computer.AppPolicyAllApps && len(bot) == 0 {
		return nil, false
	}
	apps = map[string]bool{}
	if s.AppPolicyMode == computer.AppPolicyAllApps {
		for _, a := range bot {
			apps[a] = true
		}
		return apps, true
	}
	global := map[string]bool{}
	for _, a := range s.AllowedApps {
		global[a] = true
	}
	if len(bot) == 0 {
		return global, true
	}
	for _, a := range bot {
		if global[a] {
			apps[a] = true
		}
	}
	return apps, true
}
