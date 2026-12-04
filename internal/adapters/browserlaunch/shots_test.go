package browserlaunch

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteDefaultShotAndPruneOldShots(t *testing.T) {
	state := t.TempDir()
	now := time.Now()

	oldPath, err := WriteDefaultShot(state, []byte("old-jpeg"))
	if err != nil {
		t.Fatal(err)
	}
	recentPath, err := WriteDefaultShot(state, []byte("recent-jpeg"))
	if err != nil {
		t.Fatal(err)
	}
	oldTime := now.Add(-25 * time.Hour)
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	// Non-shot file inside browser-shots/ must remain untouched.
	other := filepath.Join(ShotsDir(state), "keep.txt")
	if err := os.WriteFile(other, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(other, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	if removed := PruneOldShots(state, now); removed != 1 {
		t.Fatalf("PruneOldShots removed=%d, want 1", removed)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("old shot still exists: %v", err)
	}
	for _, keep := range []string{recentPath, other} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to remain: %v", keep, err)
		}
	}
}
