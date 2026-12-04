package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectAndReclaimRootAssignments(t *testing.T) {
	origPresence := rootAssignmentPresence
	rootAssignmentPresence = func(context.Context, string) string { return "absent" }
	t.Cleanup(func() { rootAssignmentPresence = origPresence })

	state := t.TempDir()
	base := filepath.Join(state, "root-assignments")
	a1 := filepath.Join(base, "assign-1")
	a2 := filepath.Join(base, "assign-2")
	for _, d := range []string{a1, a2} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(a1, "blob.bin"), make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(a2, "worktrees", "wt1"), 0o700); err != nil {
		t.Fatal(err)
	}

	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(outsideFile, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(base, "linked-assign")); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	if code := inspectRootAssignments(&out, &errBuf, state); code != 0 {
		t.Fatalf("inspectRootAssignments code=%d stderr=%s", code, errBuf.String())
	}
	var parsed struct {
		Count int                   `json:"count"`
		Items []rootAssignmentEntry `json:"items"`
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("parse json: %v\n%s", err, out.String())
	}
	if parsed.Count != 2 || parsed.Items[0].ID != "assign-1" || parsed.Items[0].HasWorktrees || !parsed.Items[1].HasWorktrees {
		t.Fatalf("unexpected inspect output: %+v", parsed)
	}

	// Conflicting flags refused.
	out.Reset()
	errBuf.Reset()
	if code := reclaimRootAssignment(&out, &errBuf, state, []string{"assign-1", "--dry-run", "--apply"}); code != 2 {
		t.Fatalf("expected usage error for --dry-run --apply, got code=%d", code)
	}

	// Assignment containing nested worktrees/ is refused.
	out.Reset()
	errBuf.Reset()
	if code := reclaimRootAssignment(&out, &errBuf, state, []string{"assign-2", "--apply"}); code == 0 {
		t.Fatal("assignment with nested worktrees/ must be refused")
	}

	// Active process inside assignment is refused on --apply.
	rootAssignmentPresence = func(context.Context, string) string { return "present" }
	out.Reset()
	errBuf.Reset()
	if code := reclaimRootAssignment(&out, &errBuf, state, []string{"assign-1", "--apply"}); code == 0 {
		t.Fatal("active assignment must be refused on --apply")
	}
	rootAssignmentPresence = func(context.Context, string) string { return "absent" }

	// Dry-run preserves directory.
	out.Reset()
	errBuf.Reset()
	if code := reclaimRootAssignment(&out, &errBuf, state, []string{"assign-1"}); code != 0 || !strings.Contains(out.String(), "dry-run") {
		t.Fatalf("dry-run failed: code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
	if _, err := os.Stat(a1); err != nil {
		t.Fatalf("dry-run removed assign-1: %v", err)
	}

	// Apply removes idle clean directory.
	out.Reset()
	errBuf.Reset()
	if code := reclaimRootAssignment(&out, &errBuf, state, []string{"assign-1", "--apply"}); code != 0 {
		t.Fatalf("apply failed: code=%d err=%s", code, errBuf.String())
	}
	if _, err := os.Stat(a1); !os.IsNotExist(err) {
		t.Fatalf("assign-1 should have been removed: %v", err)
	}

	// Symlinked assignment is refused and outside target untouched.
	out.Reset()
	errBuf.Reset()
	if code := reclaimRootAssignment(&out, &errBuf, state, []string{"linked-assign", "--apply"}); code == 0 {
		t.Fatal("symlinked root-assignment must be refused")
	}
	if raw, err := os.ReadFile(outsideFile); err != nil || string(raw) != "precious" {
		t.Fatalf("outside target modified: %q %v", string(raw), err)
	}
}

func TestInspectAndReclaimAllowsEmptyWorktreesShellButBlocksSymlinkOrPopulated(t *testing.T) {
	origPresence := rootAssignmentPresence
	rootAssignmentPresence = func(context.Context, string) string { return "absent" }
	t.Cleanup(func() { rootAssignmentPresence = origPresence })

	state := t.TempDir()
	base := filepath.Join(state, "root-assignments")
	emptyShell := filepath.Join(base, "empty-wt-shell")
	symlinkWT := filepath.Join(base, "symlink-wt")
	if err := os.MkdirAll(filepath.Join(emptyShell, "worktrees"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyShell, "ASSIGNMENT.md"), []byte("done"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(symlinkWT, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(symlinkWT, "worktrees")); err != nil {
		t.Fatal(err)
	}

	if hasNestedWorktreeOrGit(emptyShell) {
		t.Fatal("empty worktrees/ shell should not be treated as containing active worktrees")
	}
	if !hasNestedWorktreeOrGit(symlinkWT) {
		t.Fatal("symlinked worktrees entry must be treated conservatively as unsafe")
	}

	var out, errBuf bytes.Buffer
	if code := reclaimRootAssignment(&out, &errBuf, state, []string{"symlink-wt", "--apply"}); code == 0 {
		t.Fatal("symlinked worktrees must be refused on --apply")
	}
	out.Reset()
	errBuf.Reset()
	if code := reclaimRootAssignment(&out, &errBuf, state, []string{"empty-wt-shell", "--apply"}); code != 0 {
		t.Fatalf("empty worktrees shell should reclaim cleanly: code=%d err=%s", code, errBuf.String())
	}
	if _, err := os.Stat(emptyShell); !os.IsNotExist(err) {
		t.Fatalf("empty-wt-shell should have been removed: %v", err)
	}
}
