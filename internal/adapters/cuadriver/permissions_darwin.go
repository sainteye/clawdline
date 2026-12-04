package cuadriver

import (
	"context"
	"fmt"
	"os/exec"
	"time"
	_ "unsafe" // Required by the Darwin syscall bridge.
)

// These non-prompting framework entry points work in the release's
// CGO_ENABLED=0 build. The assembly trampolines use the C ABI via Go's
// Darwin libSystem syscall bridge so the runtime accounts for the call.
//
//go:cgo_import_dynamic axIsProcessTrusted AXIsProcessTrusted "/System/Library/Frameworks/ApplicationServices.framework/Versions/A/ApplicationServices"
//go:cgo_import_dynamic cgPreflightScreenCaptureAccess CGPreflightScreenCaptureAccess "/System/Library/Frameworks/CoreGraphics.framework/Versions/A/CoreGraphics"
//go:linkname darwinCall syscall.syscall
func darwinCall(fn, a1, a2, a3 uintptr) (uintptr, uintptr, uintptr)

func accessibilityProbeAddr() uintptr
func screenRecordingProbeAddr() uintptr

func inspectPlatform() (Status, []string) {
	if currentTarget() == "" {
		return unsupportedPlatform(), nil
	}
	ax, _, _ := darwinCall(accessibilityProbeAddr(), 0, 0, 0)
	screen, _, _ := darwinCall(screenRecordingProbeAddr(), 0, 0, 0)
	status := desktopStatus("darwin", "macos", true, true)
	status.Permissions = Permissions{
		Accessibility: byte(ax) != 0, ScreenRecording: byte(screen) != 0, CheckedOnly: true,
	}
	status.ScreenLocked = cachedScreenLocked()
	return status, nil
}

func requestPermissions(ctx context.Context, permission Permission) error {
	var pane string
	switch permission {
	case Accessibility:
		pane = "Privacy_Accessibility"
	case ScreenRecording:
		pane = "Privacy_ScreenCapture"
	default:
		return fmt.Errorf("unknown desktop permission %q", permission)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?"+pane).Run()
}
