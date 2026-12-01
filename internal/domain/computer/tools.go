package computer

import "strings"

// The closed catalog of sixteen tools an agent may call.
const (
	ToolListApps        = "list_apps"
	ToolListWindows     = "list_windows"
	ToolGetWindowState  = "get_window_state"
	ToolGetDesktopState = "get_desktop_state"
	ToolZoom            = "zoom"
	ToolLaunchApp       = "launch_app"
	ToolClick           = "click"
	ToolDoubleClick     = "double_click"
	ToolRightClick      = "right_click"
	ToolDrag            = "drag"
	ToolScroll          = "scroll"
	ToolTypeText        = "type_text"
	ToolPressKey        = "press_key"
	ToolHotkey          = "hotkey"
	ToolSetValue        = "set_value"
	ToolInvokeMenu      = "invoke_menu"
)

// ReadOnlyTools observe; MutatingTools act.
var (
	ReadOnlyTools = []string{ToolListApps, ToolListWindows, ToolGetWindowState, ToolGetDesktopState, ToolZoom}
	MutatingTools = []string{ToolLaunchApp, ToolClick, ToolDoubleClick, ToolRightClick, ToolDrag, ToolScroll,
		ToolTypeText, ToolPressKey, ToolHotkey, ToolSetValue, ToolInvokeMenu}
	// AllowedTools is the whole catalog; nothing else is ever dispatched.
	AllowedTools = append(append([]string{}, ReadOnlyTools...), MutatingTools...)
)

// forbidden names a driver may offer and the bridge never allows, whatever
// a setting says.
var forbidden = map[string]bool{
	"bring_to_front": true, "kill_app": true, "clipboard_read": true, "clipboard_write": true,
	"start_recording": true, "stop_recording": true, "set_config": true, "get_config": true,
	"new_session": true, "end_session": true,
}

func in(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// IsForbidden reports a tool that must never be allowed: the explicit list,
// any browser_* tool, and recording, config or session tools.
func IsForbidden(tool string) bool {
	if forbidden[tool] || strings.HasPrefix(tool, "browser_") {
		return true
	}
	for _, w := range []string{"record", "config", "session"} {
		if strings.Contains(tool, w) {
			return true
		}
	}
	return false
}

// IsAllowed reports a tool in the closed catalog.
func IsAllowed(tool string) bool { return !IsForbidden(tool) && in(AllowedTools, tool) }

// IsReadOnly reports a tool that does not act on the computer.
func IsReadOnly(tool string) bool { return in(ReadOnlyTools, tool) }

// IsMetadataOnly reports a read that shows no screen content, so it stays
// allowed while a person has taken over.
func IsMetadataOnly(tool string) bool { return tool == ToolListApps || tool == ToolListWindows }

// IsCapture reports a read that captures screen content; it pauses while a
// person has taken over so their secret input is never captured.
func IsCapture(tool string) bool {
	return tool == ToolGetWindowState || tool == ToolGetDesktopState || tool == ToolZoom
}

// IsPrivateInput reports a tool whose text, keys or values are never stored.
func IsPrivateInput(tool string) bool {
	return tool == ToolTypeText || tool == ToolSetValue || tool == ToolHotkey || tool == ToolPressKey
}
