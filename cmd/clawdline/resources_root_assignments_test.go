package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectAndReclaimRootAssignments(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(a1, "receipt.json"), []byte(`{"state":"closed","forced":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a2, "small.txt"), []byte("hi"), 0o600); err != nil {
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
	if parsed.Count != 2 || parsed.Items[0].ID != "assign-1" || !parsed.Items[0].Closed {
		t.Fatalf("unexpected inspect output: %+v", parsed)
	}

	// Dry-run preserves directory.
	out.Reset()
	errBuf.Reset()
	if code := reclaimRootAssignment(&out, &errBuf, state, []string{"assign-1"}); code != 0 || !strings.Contains(out.String(), "dry-run") {
		t.Fatalf("dry-run failed: code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
	if _, err := os.Stat(a1); err != nil {
		t.Fatalf("dry-run removed assign-1: %v", err)
	}

	// Apply removes verified directory.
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
