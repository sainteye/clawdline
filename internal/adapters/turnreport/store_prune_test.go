package turnreport

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneStoredEvictsOldestOverBudgetAndKeepsNewest(t *testing.T) {
	state := t.TempDir()
	now := time.Now()
	makeReport := func(idx int, age time.Duration, size int) string {
		id := fmt.Sprintf("2026-12-01-%032x", idx)
		dir := filepath.Join(ReportsDir(state), id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		page := filepath.Join(dir, PageName)
		buf := make([]byte, size)
		copy(buf, generatorMarker)
		if err := os.WriteFile(page, buf, 0o600); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(-age)
		if err := os.Chtimes(page, mt, mt); err != nil {
			t.Fatal(err)
		}
		return id
	}

	r1 := makeReport(1, 3*time.Hour, 4096)
	r2 := makeReport(2, 2*time.Hour, 4096)
	r3 := makeReport(3, 1*time.Hour, 4096)

	// Unrelated directory, foreign HTML without generator marker, and report dir
	// with an extra user attachment must all be left untouched.
	extra := filepath.Join(ReportsDir(state), "custom-notes")
	if err := os.MkdirAll(extra, 0o700); err != nil {
		t.Fatal(err)
	}
	foreignID := fmt.Sprintf("2026-12-01-%032x", 98)
	foreignDir := filepath.Join(ReportsDir(state), foreignID)
	if err := os.MkdirAll(foreignDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(foreignDir, PageName), make([]byte, 8192), 0o600); err != nil {
		t.Fatal(err)
	}
	attachedID := makeReport(99, 4*time.Hour, 4096)
	attachedNote := filepath.Join(ReportsDir(state), attachedID, "notes.txt")
	if err := os.WriteFile(attachedNote, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}

	removed, freed, err := PruneStored(state, 5000)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 || freed != 8192 {
		t.Fatalf("removed=%d freed=%d, want 2 and 8192", removed, freed)
	}
	for _, gone := range []string{r1, r2} {
		if _, err := os.Stat(filepath.Join(ReportsDir(state), gone)); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be pruned, err=%v", gone, err)
		}
	}
	for _, keep := range []string{
		filepath.Join(ReportsDir(state), r3, PageName),
		extra,
		filepath.Join(foreignDir, PageName),
		attachedNote,
	} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to remain: %v", keep, err)
		}
	}
}
