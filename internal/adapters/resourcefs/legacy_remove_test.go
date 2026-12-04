package resourcefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInspectAndRemoveLegacyScratchWithInternalNodeBinSymlink(t *testing.T) {
	ctx := context.Background()
	parent := t.TempDir()
	work := filepath.Join(parent, "work")
	binDir := filepath.Join(work, "web", "node_modules", ".bin")
	targetDir := filepath.Join(work, "web", "node_modules", "typescript", "bin")
	roDir := filepath.Join(work, "gocache", "mod")
	for _, d := range []string{binDir, targetDir, roDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	targetFile := filepath.Join(targetDir, "tsc")
	if err := os.WriteFile(targetFile, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../typescript/bin/tsc", filepath.Join(binDir, "tsc")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(roDir, "pkg.a"), []byte("archive"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })

	snap, err := InspectLegacyScratch(ctx, work)
	if err != nil {
		t.Fatalf("valid internal node_modules/.bin symlink should be allowed: %v", err)
	}
	if snap.Digest == "" {
		t.Fatal("expected non-empty digest")
	}
	if err := RemoveLegacyScratchRooted(parent, "work"); err != nil {
		t.Fatalf("RemoveLegacyScratchRooted failed: %v", err)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Fatalf("work dir should be gone: %v", err)
	}
}

func TestInspectLegacyScratchRejectsUnsafeSymlinksAndNestedGit(t *testing.T) {
	ctx := context.Background()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		setup func(work string) error
	}{
		{
			name: "outside symlink in root",
			setup: func(work string) error {
				return os.Symlink(outsideFile, filepath.Join(work, "leak"))
			},
		},
		{
			name: "relative escape from node_modules/.bin",
			setup: func(work string) error {
				bin := filepath.Join(work, "node_modules", ".bin")
				if err := os.MkdirAll(bin, 0o700); err != nil {
					return err
				}
				return os.Symlink("../../../outside", filepath.Join(bin, "escape"))
			},
		},
		{
			name: "dangling symlink in node_modules/.bin",
			setup: func(work string) error {
				bin := filepath.Join(work, "node_modules", ".bin")
				if err := os.MkdirAll(bin, 0o700); err != nil {
					return err
				}
				return os.Symlink("../missing/cli.js", filepath.Join(bin, "dangling"))
			},
		},
		{
			name: "directory symlink in node_modules/.bin",
			setup: func(work string) error {
				bin := filepath.Join(work, "node_modules", ".bin")
				dir := filepath.Join(work, "node_modules", "pkg")
				if err := os.MkdirAll(bin, 0o700); err != nil {
					return err
				}
				if err := os.MkdirAll(dir, 0o700); err != nil {
					return err
				}
				return os.Symlink("../pkg", filepath.Join(bin, "dirlink"))
			},
		},
		{
			name: "nested .git directory",
			setup: func(work string) error {
				return os.MkdirAll(filepath.Join(work, "sub", ".git"), 0o700)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			work := filepath.Join(t.TempDir(), "work")
			if err := os.MkdirAll(work, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := tc.setup(work); err != nil {
				t.Fatal(err)
			}
			_, err := InspectLegacyScratch(ctx, work)
			if !errors.Is(err, ErrUnsafe) {
				t.Fatalf("expected ErrUnsafe for %s, got %v", tc.name, err)
			}
			if raw, rerr := os.ReadFile(outsideFile); rerr != nil || string(raw) != "keep" {
				t.Fatalf("outside target modified: %q %v", string(raw), rerr)
			}
		})
	}
}
