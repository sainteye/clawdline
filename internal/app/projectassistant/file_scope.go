package projectassistant

import (
	"errors"
	"os"
	"path/filepath"
)

// WorkspaceOutsideBotScratch checks directory identity as well as spelling. A
// case-folding volume can resolve two different absolute paths to one directory.
func WorkspaceOutsideBotScratch(path, scratch string) bool {
	if scratch == "" {
		return true
	}
	namespace, err := os.Stat(filepath.Dir(scratch))
	if err != nil {
		return false
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if err == nil && os.SameFile(info, namespace) {
			return false
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return false
		}
		if dir == filepath.Dir(dir) {
			return true
		}
	}
}
