package project

import (
	"os"
	"path/filepath"
)

// UsablePath is StartPoints.UsablePath.
func UsablePath(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// PathEnv puts the daemon's stable CLI directory first in a launch shell's PATH.
func PathEnv(bin string) string {
	return "PATH=" + ShellQuoted(bin) + string(os.PathListSeparator) + `"$PATH"`
}
