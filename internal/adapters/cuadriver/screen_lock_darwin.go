package cuadriver

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

const screenLockProbeTimeout = 1 * time.Second

func screenLocked() bool {
	ctx, cancel := context.WithTimeout(context.Background(), screenLockProbeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-n", "Root", "-d1").Output()
	if err != nil {
		return false
	}
	return parseDarwinScreenLocked(string(out))
}

// parseDarwinScreenLocked checks IORegistry Root properties for macOS screen
// lock indicators. Both IOConsoleLocked and CGSSessionScreenIsLocked report Yes
// while the Lock Screen is active.
func parseDarwinScreenLocked(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		if hasIORegBoolTrue(line, `"IOConsoleLocked"`) || hasIORegBoolTrue(line, `"CGSSessionScreenIsLocked"`) {
			return true
		}
	}
	return false
}

func hasIORegBoolTrue(line, key string) bool {
	idx := strings.Index(line, key)
	if idx < 0 {
		return false
	}
	rest := strings.TrimLeft(line[idx+len(key):], " \t")
	if !strings.HasPrefix(rest, "=") {
		return false
	}
	rest = strings.TrimLeft(rest[1:], " \t")
	if !strings.HasPrefix(rest, "Yes") {
		return false
	}
	if len(rest) == len("Yes") {
		return true
	}
	next := rest[len("Yes")]
	return next == ',' || next == '}' || next == ' ' || next == '\t' || next == '\r'
}
