package codegraph

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCodegraphManifestRetainsActiveAndOnePreviousAndIgnoresSymlinks(t *testing.T) {
	cacheDir := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "precious")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(cacheDir, "runtime-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(cacheDir, "bridge-link.cjs")); err != nil {
		t.Fatal(err)
	}

	for _, step := range []struct{ bundle, bridge string }{
		{"runtime-aaa", "bridge-aaa.cjs"},
		{"runtime-bbb", "bridge-bbb.cjs"},
		{"runtime-ccc", "bridge-ccc.cjs"},
	} {
		if err := os.MkdirAll(filepath.Join(cacheDir, step.bundle), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cacheDir, step.bridge), []byte("js"), 0o600); err != nil {
			t.Fatal(err)
		}
		recordAndPruneCodegraphManifestLocked(cacheDir, step.bundle, step.bridge)
	}

	for _, gone := range []string{"runtime-aaa", "bridge-aaa.cjs"} {
		if _, err := os.Stat(filepath.Join(cacheDir, gone)); !os.IsNotExist(err) {
			t.Fatalf("%s should have been pruned: %v", gone, err)
		}
	}
	for _, keep := range []string{
		filepath.Join(cacheDir, "runtime-bbb"),
		filepath.Join(cacheDir, "runtime-ccc"),
		filepath.Join(cacheDir, "bridge-bbb.cjs"),
		filepath.Join(cacheDir, "bridge-ccc.cjs"),
		outsideFile,
	} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to remain: %v", keep, err)
		}
	}
}

func TestCodegraphManifestFirstUpgradeCorruptAndSymlinkSafety(t *testing.T) {
	t.Run("first upgrade without manifest keeps newest existing bundle and bridge", func(t *testing.T) {
		cacheDir := t.TempDir()
		t1 := time.Now().Add(-2 * time.Hour)
		t2 := time.Now().Add(-1 * time.Hour)
		for _, item := range []struct {
			bundle, bridge string
			ts             time.Time
		}{
			{"runtime-aaa", "bridge-aaa.cjs", t1},
			{"runtime-bbb", "bridge-bbb.cjs", t2},
			{"runtime-ccc", "bridge-ccc.cjs", time.Now()},
		} {
			bDir := filepath.Join(cacheDir, item.bundle)
			if err := os.MkdirAll(bDir, 0o700); err != nil {
				t.Fatal(err)
			}
			brFile := filepath.Join(cacheDir, item.bridge)
			if err := os.WriteFile(brFile, []byte("js"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(bDir, item.ts, item.ts); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(brFile, item.ts, item.ts); err != nil {
				t.Fatal(err)
			}
		}

		recordAndPruneCodegraphManifestLocked(cacheDir, "runtime-ccc", "bridge-ccc.cjs")

		for _, gone := range []string{"runtime-aaa", "bridge-aaa.cjs"} {
			if _, err := os.Stat(filepath.Join(cacheDir, gone)); !os.IsNotExist(err) {
				t.Fatalf("%s should have been pruned on first upgrade: %v", gone, err)
			}
		}
		for _, keep := range []string{"runtime-bbb", "runtime-ccc", "bridge-bbb.cjs", "bridge-ccc.cjs"} {
			if _, err := os.Stat(filepath.Join(cacheDir, keep)); err != nil {
				t.Fatalf("expected %s to remain: %v", keep, err)
			}
		}
	})

	t.Run("corrupted manifest aborts pruning", func(t *testing.T) {
		cacheDir := t.TempDir()
		for _, item := range []struct{ bundle, bridge string }{
			{"runtime-aaa", "bridge-aaa.cjs"},
			{"runtime-bbb", "bridge-bbb.cjs"},
			{"runtime-ccc", "bridge-ccc.cjs"},
		} {
			if err := os.MkdirAll(filepath.Join(cacheDir, item.bundle), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(cacheDir, item.bridge), []byte("js"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(cacheDir, codegraphRuntimeManifestFile), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}

		recordAndPruneCodegraphManifestLocked(cacheDir, "runtime-ccc", "bridge-ccc.cjs")

		for _, keep := range []string{
			"runtime-aaa", "runtime-bbb", "runtime-ccc",
			"bridge-aaa.cjs", "bridge-bbb.cjs", "bridge-ccc.cjs",
		} {
			if _, err := os.Stat(filepath.Join(cacheDir, keep)); err != nil {
				t.Fatalf("corrupted manifest must not prune %s: %v", keep, err)
			}
		}
	})

	t.Run("symlinked manifest aborts pruning and leaves outside target untouched", func(t *testing.T) {
		cacheDir := t.TempDir()
		outside := t.TempDir()
		outsideTarget := filepath.Join(outside, "manifest.json")
		if err := os.WriteFile(outsideTarget, []byte(`{"sentinel":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, item := range []struct{ bundle, bridge string }{
			{"runtime-aaa", "bridge-aaa.cjs"},
			{"runtime-bbb", "bridge-bbb.cjs"},
			{"runtime-ccc", "bridge-ccc.cjs"},
		} {
			if err := os.MkdirAll(filepath.Join(cacheDir, item.bundle), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(cacheDir, item.bridge), []byte("js"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(outsideTarget, filepath.Join(cacheDir, codegraphRuntimeManifestFile)); err != nil {
			t.Fatal(err)
		}

		recordAndPruneCodegraphManifestLocked(cacheDir, "runtime-ccc", "bridge-ccc.cjs")

		raw, err := os.ReadFile(outsideTarget)
		if err != nil || string(raw) != `{"sentinel":true}` {
			t.Fatalf("outside manifest target was modified: %q err=%v", string(raw), err)
		}
		for _, keep := range []string{
			"runtime-aaa", "runtime-bbb", "runtime-ccc",
			"bridge-aaa.cjs", "bridge-bbb.cjs", "bridge-ccc.cjs",
		} {
			if _, err := os.Stat(filepath.Join(cacheDir, keep)); err != nil {
				t.Fatalf("symlinked manifest must not prune %s: %v", keep, err)
			}
		}
	})
}
