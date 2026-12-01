package cuadriver

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func inspectPlatform() (Status, []string) {
	if currentTarget() == "" {
		return unsupportedPlatform(), nil
	}
	authority := xAuthority()
	status, display := classifyLinuxSession(os.Getenv, userSocket, func(display string) string {
		if authority == "" {
			return ""
		}
		return findDisplay("/tmp/.X11-unix", display, userSocket)
	})
	switch status.SessionKind {
	case "linux-sway":
		return status, []string{"CUA_DRIVER_RS_ENABLE_WAYLAND=1"}
	case "linux-x11":
		return status, []string{"DISPLAY=" + display, "XAUTHORITY=" + authority}
	default:
		return status, nil
	}
}

func userSocket(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSocket != 0 && ownedByCurrentUser(info)
}

func xAuthority() string {
	path := os.Getenv("XAUTHORITY")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		path = filepath.Join(home, ".Xauthority")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || !ownedByCurrentUser(info) {
		return ""
	}
	return path
}

func findDisplay(folder, display string, socket func(string) bool) string {
	if display != "" {
		displayNum, ok := strings.CutPrefix(display, ":")
		if !ok {
			return ""
		}
		num, _, _ := strings.Cut(displayNum, ".")
		if validDisplayNumber(num) && socket(filepath.Join(folder, "X"+num)) {
			return display
		}
		return ""
	}
	dir, err := os.Open(folder)
	if err != nil {
		return ""
	}
	defer dir.Close()
	var selected string
	for {
		entries, err := dir.ReadDir(32)
		for _, entry := range entries {
			num, ok := strings.CutPrefix(entry.Name(), "X")
			if ok && (selected == "" || num < selected) && validDisplayNumber(num) && socket(filepath.Join(folder, entry.Name())) {
				selected = num
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return ""
		}
	}
	if selected == "" {
		return ""
	}
	return ":" + selected
}

func validDisplayNumber(num string) bool {
	for _, c := range num {
		if c < '0' || c > '9' {
			return false
		}
	}
	_, err := strconv.ParseUint(num, 10, 32)
	return err == nil
}
