package codegraph

import (
	"os"
	"path/filepath"
	"testing"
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
