package cuadriver

import (
	"context"
	"runtime"
	"strings"
)

type Status struct {
	Supported               bool        `json:"supported"`
	Platform                string      `json:"platform"`
	SessionKind             string      `json:"session_kind"`
	BackgroundPixelVerified bool        `json:"background_pixel_verified"`
	Permissions             Permissions `json:"permissions"`
	ScreenLocked            bool        `json:"screen_locked,omitempty"`
	ReasonCode              string      `json:"reason_code,omitempty"`
}

// Permissions describes the current process's non-prompting preflight.
// CheckedOnly distinguishes inspected grants from unavailable signals.
type Permissions struct {
	Accessibility   bool `json:"accessibility"`
	ScreenRecording bool `json:"screen_recording"`
	CheckedOnly     bool `json:"checked_only"`
	Prompted        bool `json:"prompted"`
}

type Permission string

const (
	Accessibility   Permission = "accessibility"
	ScreenRecording Permission = "screen_recording"
)

// PlatformStatus inspects the current desktop and permission state without
// launching the driver or opening System Settings.
func PlatformStatus() Status {
	status, _ := inspectPlatform()
	return status
}

// ScreenLocked reports whether the current interactive desktop screen is locked.
// Unknown or unsupported platforms answer false so callers are not falsely blocked.
func ScreenLocked() bool {
	return screenLocked()
}

// RequestPermissions opens the specified privacy pane following an explicit
// setup action. The user grants the permission in System Settings.
func RequestPermissions(ctx context.Context, permission Permission) error {
	return requestPermissions(ctx, permission)
}

func desktopStatus(platform, kind string, supported, background bool) Status {
	status := Status{Platform: platform, SessionKind: kind, Supported: supported, BackgroundPixelVerified: background}
	if !supported {
		status.ReasonCode = ErrPlatformUnsupported.Error()
	}
	return status
}

func classifyLinuxSession(getenv func(string) string, swaySocket func(string) bool, x11Display func(string) string) (Status, string) {
	sway := getenv("SWAYSOCK")
	if sway != "" && swaySocket(sway) {
		return desktopStatus("linux", "linux-sway", true, false), ""
	}
	if sway != "" || getenv("WAYLAND_DISPLAY") != "" || getenv("WAYLAND_SOCKET") != "" ||
		strings.EqualFold(getenv("XDG_SESSION_TYPE"), "wayland") ||
		getenv("HYPRLAND_INSTANCE_SIGNATURE") != "" {
		return desktopStatus("linux", "linux-wayland-unsupported", false, false), ""
	}
	if display := x11Display(getenv("DISPLAY")); display != "" {
		return desktopStatus("linux", "linux-x11", true, true), display
	}
	return desktopStatus("linux", "linux-headless", false, false), ""
}

func unsupportedPlatform() Status {
	return desktopStatus(runtime.GOOS, runtime.GOOS+"-unsupported", false, false)
}
