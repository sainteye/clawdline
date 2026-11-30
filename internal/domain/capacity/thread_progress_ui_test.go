package capacity

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

// The thread page's progress card owns these bounds in TypeScript.
func TestThreadProgressUIBoundsAreRegistered(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), "web/console/src/project-assistants/thread-progress.ts"))
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]Entry{}
	for _, row := range Register() {
		entries[row.Name] = row
	}
	for field, name := range map[string]string{
		"stuckSeconds": "console.thread_progress_stuck_seconds",
		"recentSteps":  "console.thread_progress_recent_steps",
	} {
		match := regexp.MustCompile(field + `: ([0-9]+)`).FindStringSubmatch(string(raw))
		if len(match) != 2 {
			t.Fatalf("missing thread progress bound %s", field)
		}
		n, _ := strconv.ParseInt(match[1], 10, 64)
		row, ok := entries[name]
		if !ok {
			t.Errorf("unregistered thread progress bound: %s", name)
			continue
		}
		if row.Limit != n {
			t.Errorf("%s: registry %d, UI %d", name, row.Limit, n)
		}
	}
}
