package projectassistantacp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestSweepOrphanRuntimeDirsReclaimsExpiredOrphansAndProtectsActiveAndLegacy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix flock semantics")
	}
	state := t.TempDir()
	bot := pa.Bot{
		Key: pa.BotKey{MachineID: "m1", BotID: "b1"},
	}

	// 1. Live leased directory held by current process must never be removed.
	activeDir, _, releaseActive, err := allocateRuntimeDir(state, bot)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseActive()

	// 2. Unheld leased directory within grace period must be kept.
	runtimeRoot := filepath.Join(state, "project-assistants", "runtime")
	now := time.Now()
	graceDir := filepath.Join(runtimeRoot, "grace-orphan")
	if err := os.MkdirAll(filepath.Join(graceDir, "tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeLeaseMeta(t, graceDir, now.Add(-10*time.Minute).Unix())

	// 3. Unheld leased directory past grace period must be removed.
	expiredDir := filepath.Join(runtimeRoot, "expired-orphan")
	if err := os.MkdirAll(filepath.Join(expiredDir, "tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(expiredDir, "tmp", "junk"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeLeaseMeta(t, expiredDir, now.Add(-2*time.Hour).Unix())

	// 4. Legacy lockless directory must only be counted and never deleted.
	legacyDir := filepath.Join(runtimeRoot, "legacy-unleased")
	if err := os.MkdirAll(filepath.Join(legacyDir, "tmp"), 0o700); err != nil {
		t.Fatal(err)
	}

	// 5. Symlink directory inside runtime root must be ignored safely.
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "precious.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(runtimeRoot, "linked-dir")); err != nil {
		t.Fatal(err)
	}

	rep := SweepOrphanRuntimeDirs(state, now)
	if rep.Removed != 1 || rep.KeptActive != 1 || rep.KeptGrace != 1 || rep.LegacyUnleased != 1 || rep.KeptUnsafe != 1 {
		t.Fatalf("unexpected sweep report: %+v", rep)
	}
	if _, err := os.Stat(expiredDir); !os.IsNotExist(err) {
		t.Fatalf("expired orphan still exists: %v", err)
	}
	for _, keep := range []string{activeDir, graceDir, legacyDir, outsideFile} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to remain: %v", keep, err)
		}
	}
}

func writeLeaseMeta(t *testing.T, dir string, createdAt int64) {
	t.Helper()
	raw, err := json.Marshal(runtimeLeaseMetadata{
		Kind:      "bot_runtime",
		PID:       999999,
		CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, runtimeLeaseFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAdapterManifestRetainsActiveAndOnePreviousAndIgnoresSymlinks(t *testing.T) {
	parent := t.TempDir()
	v1 := filepath.Join(parent, "claude-1.0.0")
	v2 := filepath.Join(parent, "claude-2.0.0")
	v3 := filepath.Join(parent, "claude-3.0.0")
	other := filepath.Join(parent, "codex-1.0.0")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "keep")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(parent, "claude-0.9.0")); err != nil {
		t.Fatal(err)
	}

	provisionLock.Lock()
	for _, step := range []struct {
		dir, name string
	}{
		{v1, "claude-1.0.0"},
		{v2, "claude-2.0.0"},
		{v3, "claude-3.0.0"},
	} {
		if err := os.MkdirAll(step.dir, 0o700); err != nil {
			provisionLock.Unlock()
			t.Fatal(err)
		}
		recordAndPruneAdapterManifestLocked(parent, "claude", step.name)
	}
	provisionLock.Unlock()

	if _, err := os.Stat(v1); !os.IsNotExist(err) {
		t.Fatalf("oldest adapter v1 should have been pruned: %v", err)
	}
	for _, keep := range []string{v2, v3, other, outsideFile} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to remain: %v", keep, err)
		}
	}
}

func TestAdapterManifestFirstUpgradeCorruptAndSymlinkSafety(t *testing.T) {
	t.Run("first upgrade without manifest seeds rollback copy from newest existing sibling", func(t *testing.T) {
		parent := t.TempDir()
		v1 := filepath.Join(parent, "claude-1.0.0")
		v2 := filepath.Join(parent, "claude-2.0.0")
		v3 := filepath.Join(parent, "claude-3.0.0")
		for _, dir := range []string{v1, v2, v3} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		t1 := time.Now().Add(-2 * time.Hour)
		t2 := time.Now().Add(-1 * time.Hour)
		if err := os.Chtimes(v1, t1, t1); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(v2, t2, t2); err != nil {
			t.Fatal(err)
		}

		provisionLock.Lock()
		recordAndPruneAdapterManifestLocked(parent, "claude", "claude-3.0.0")
		provisionLock.Unlock()

		if _, err := os.Stat(v1); !os.IsNotExist(err) {
			t.Fatalf("oldest sibling v1 should have been pruned on first upgrade: %v", err)
		}
		for _, keep := range []string{v2, v3} {
			if _, err := os.Stat(keep); err != nil {
				t.Fatalf("expected %s to remain after first upgrade: %v", keep, err)
			}
		}
	})

	t.Run("corrupted manifest aborts pruning", func(t *testing.T) {
		parent := t.TempDir()
		v1 := filepath.Join(parent, "claude-1.0.0")
		v2 := filepath.Join(parent, "claude-2.0.0")
		v3 := filepath.Join(parent, "claude-3.0.0")
		for _, dir := range []string{v1, v2, v3} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(parent, adapterManifestFileName), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}

		provisionLock.Lock()
		recordAndPruneAdapterManifestLocked(parent, "claude", "claude-3.0.0")
		provisionLock.Unlock()

		for _, keep := range []string{v1, v2, v3} {
			if _, err := os.Stat(keep); err != nil {
				t.Fatalf("corrupted manifest must not prune %s: %v", keep, err)
			}
		}
	})

	t.Run("symlinked manifest aborts pruning and leaves target untouched", func(t *testing.T) {
		parent := t.TempDir()
		outside := t.TempDir()
		outsideTarget := filepath.Join(outside, "manifest.json")
		if err := os.WriteFile(outsideTarget, []byte(`{"sentinel":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		v1 := filepath.Join(parent, "claude-1.0.0")
		v2 := filepath.Join(parent, "claude-2.0.0")
		v3 := filepath.Join(parent, "claude-3.0.0")
		for _, dir := range []string{v1, v2, v3} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(outsideTarget, filepath.Join(parent, adapterManifestFileName)); err != nil {
			t.Fatal(err)
		}

		provisionLock.Lock()
		recordAndPruneAdapterManifestLocked(parent, "claude", "claude-3.0.0")
		provisionLock.Unlock()

		raw, err := os.ReadFile(outsideTarget)
		if err != nil || string(raw) != `{"sentinel":true}` {
			t.Fatalf("outside manifest target was modified: %q err=%v", string(raw), err)
		}
		for _, keep := range []string{v1, v2, v3} {
			if _, err := os.Stat(keep); err != nil {
				t.Fatalf("symlinked manifest must not prune %s: %v", keep, err)
			}
		}
	})
}
