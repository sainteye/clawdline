package computerbridge

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

var (
	targetFields = []string{"window_id", "element_token", "capture_id", "scope", "delivery_mode"}
	pointFields  = []string{"x", "y"}
	toolFields   = map[string][]string{
		computer.ToolListApps:        {},
		computer.ToolListWindows:     {"app_id"},
		computer.ToolGetWindowState:  {"window_id", "delivery_mode"},
		computer.ToolGetDesktopState: {},
		computer.ToolZoom:            append([]string{"width", "height"}, append(targetFields, pointFields...)...),
		computer.ToolLaunchApp:       {"app_id"},
		computer.ToolClick:           append(append([]string{}, targetFields...), pointFields...),
		computer.ToolDoubleClick:     append(append([]string{}, targetFields...), pointFields...),
		computer.ToolRightClick:      append(append([]string{}, targetFields...), pointFields...),
		computer.ToolDrag:            append([]string{"from_x", "from_y", "to_x", "to_y"}, targetFields...),
		computer.ToolScroll:          append([]string{"dx", "dy"}, append(targetFields, pointFields...)...),
		computer.ToolTypeText:        append([]string{"text"}, targetFields...),
		computer.ToolPressKey:        append([]string{"key"}, targetFields...),
		computer.ToolHotkey:          append([]string{"keys"}, targetFields...),
		computer.ToolSetValue:        append([]string{"value"}, targetFields...),
		computer.ToolInvokeMenu:      append([]string{"path"}, targetFields...),
	}
)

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
		case k == "launch_path" || k == "args":
			return nil, badRequest("%s is not allowed; launch an app by its app_id", k)
		case !allowed[k]:
			return nil, badRequest("unknown field %q for %s", k, tool)
		}
	}
	if mode := str(args, "delivery_mode"); mode == "foreground" && !allowForeground {
		return nil, computer.Refuse(computer.CodeForegroundNotAllowed, "foreground delivery is not allowed")
	} else if mode != "" && mode != "foreground" && mode != "background" {
		return nil, badRequest("delivery_mode must be background or foreground")
	}
	return args, nil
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
