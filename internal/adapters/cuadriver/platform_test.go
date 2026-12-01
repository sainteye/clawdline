package cuadriver

import (
	"testing"
)

func TestLinuxSessionMatrix(t *testing.T) {
	for _, test := range []struct {
		name       string
		env        map[string]string
		x11, sway  bool
		display    string
		kind       string
		background bool
	}{
		{"X11", map[string]string{"DISPLAY": ":7"}, true, false, ":7", "linux-x11", true},
		{"inherited X11 display missing", nil, true, false, ":7", "linux-x11", true},
		{"other user or missing Xauthority", map[string]string{"DISPLAY": ":7"}, false, false, "", "linux-headless", false},
		{"Sway", map[string]string{"SWAYSOCK": "/run/user/1/sway", "WAYLAND_DISPLAY": "wayland-1"}, false, true, "", "linux-sway", false},
		{"stale Sway socket", map[string]string{"SWAYSOCK": "/run/user/1/sway"}, true, false, "", "linux-wayland-unsupported", false},
		{"GNOME Wayland with XWayland", map[string]string{"XDG_SESSION_TYPE": "wayland", "DISPLAY": ":7"}, true, false, "", "linux-wayland-unsupported", false},
		{"KDE Wayland", map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, true, false, "", "linux-wayland-unsupported", false},
		{"Hyprland", map[string]string{"HYPRLAND_INSTANCE_SIGNATURE": "example", "DISPLAY": ":7"}, true, false, "", "linux-wayland-unsupported", false},
		{"headless", nil, false, false, "", "linux-headless", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			status, display := classifyLinuxSession(func(k string) string { return test.env[k] },
				func(string) bool { return test.sway },
				func(provided string) string {
					if !test.x11 {
						return ""
					}
					if provided == "" {
						return ":7"
					}
					return provided
				})
			supported := test.kind == "linux-x11" || test.kind == "linux-sway"
			reason := ""
			if !supported {
				reason = ErrPlatformUnsupported.Error()
			}
			if status.Platform != "linux" || status.SessionKind != test.kind || status.Supported != supported ||
				status.BackgroundPixelVerified != test.background || status.ReasonCode != reason || display != test.display {
				t.Fatalf("status = %+v, display = %q", status, display)
			}
		})
	}
}
