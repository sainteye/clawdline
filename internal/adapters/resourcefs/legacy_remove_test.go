package resourcefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/taskresource"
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
	if err := RemoveReviewedLegacyScratch(ctx, parent, "work", snap.Digest); err != nil {
		t.Fatalf("RemoveReviewedLegacyScratch failed: %v", err)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Fatalf("work dir should be gone: %v", err)
	}
}

func TestLegacyScratchRemovesSourceCopiesAndLinks(t *testing.T) {
	parent := t.TempDir()
	work := filepath.Join(parent, "work")
	source := filepath.Join(work, "copy", "internal", "adapters", "artifacts")
	if err := os.MkdirAll(source, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "result.json"), []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	target := filepath.Join(outside, "keep")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, destination := range map[string]string{"directory": outside, "file": target, "dangling": "missing"} {
		if err := os.Symlink(destination, filepath.Join(work, name)); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	snap, err := InspectLegacyScratch(ctx, work)
	if err != nil {
		t.Fatalf("disposable scratch was kept: %v", err)
	}
	if err := RemoveReviewedLegacyScratch(ctx, parent, "work", snap.Digest); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(target); err != nil || string(raw) != "keep" {
		t.Fatalf("outside target changed: %q, %v", raw, err)
	}
	if _, err := os.Lstat(work); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("scratch remains: %v", err)
	}
}

func TestLegacyScratchReportsGitBoundary(t *testing.T) {
	work := t.TempDir()
	gitdir := filepath.Join(work, "clone", ".git")
	if err := os.MkdirAll(gitdir, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := InspectLegacyScratch(context.Background(), work)
	var boundary *taskresource.ScratchBoundaryError
	if !errors.As(err, &boundary) || boundary.Rule != "nested_repository" || boundary.Path != "clone/.git" {
		t.Fatalf("missing Git preservation reason: %v", err)
	}
}

func TestLegacyScratchRemovalRefusesChangedTree(t *testing.T) {
	ctx := context.Background()
	parent := t.TempDir()
	work := filepath.Join(parent, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	snap, err := InspectLegacyScratch(ctx, work)
	if err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(work, "new-data")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveReviewedLegacyScratch(ctx, parent, "work", snap.Digest); !errors.Is(err, taskresource.ErrScratchChanged) {
		t.Fatalf("removal used an outdated proof: %v", err)
	}
	if got, err := os.ReadFile(keep); err != nil || string(got) != "keep" {
		t.Fatalf("new data was touched: %q, %v", got, err)
	}
}

type afterScratchSnapshot struct {
	context.Context
	checks int
	change func()
}

func (c *afterScratchSnapshot) Err() error {
	c.checks++
	if c.checks == 2 {
		c.change()
	}
	return c.Context.Err()
}

func TestLegacyScratchPreservesRepositoryMovedInAfterFinalSnapshot(t *testing.T) {
	parent := t.TempDir()
	work := filepath.Join(parent, "work")
	incoming := filepath.Join(parent, "incoming")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(incoming, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(incoming, "uncommitted"), []byte("unique"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	snap, err := InspectLegacyScratch(ctx, work)
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(work, "clone")
	gate := &afterScratchSnapshot{Context: ctx, change: func() {
		if err := os.Rename(incoming, moved); err != nil {
			t.Fatal(err)
		}
	}}
	err = RemoveReviewedLegacyScratch(gate, parent, "work", snap.Digest)
	if !errors.Is(err, taskresource.ErrScratchChanged) {
		t.Fatalf("expected a changed tree after the concurrent move, got %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(moved, "uncommitted")); err != nil || string(got) != "unique" {
		t.Fatalf("new repository was touched: %q, %v", got, err)
	}
}
