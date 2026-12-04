package resourcefs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

func TestSharedGoTrimKeepsRecentEntriesUnknownDataAndOwnership(t *testing.T) {
	root, r := ownedResource(t)
	r.Owner.Kind, r.Class = "shared_go", taskresource.Cache
	path, err := root.GoCachePath(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(path, "ab"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(path, "ab", fmt.Sprintf("%064x-d", 1))
	recent := filepath.Join(path, "ab", fmt.Sprintf("%064x-d", 2))
	unknown := filepath.Join(path, "keep-unknown")
	for _, p := range []string{old, recent, unknown} {
		if err := os.WriteFile(p, []byte("cache bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	then := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	before, err := root.Snapshot(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(old)
	if err != nil {
		t.Fatal(err)
	}
	a, known := allocatedBytes(info)
	budget := before.Logical - info.Size()
	if known {
		budget = before.Allocated - a
	}
	authorize := func() (bool, error) { return true, nil }
	removed, err := root.TrimGoCache(context.Background(), r, before.Digest, budget, authorize)
	if err != nil || removed.Logical != info.Size() {
		t.Fatal(removed, err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old entry retained", err)
	}
	for _, p := range []string{recent, unknown, filepath.Join(root.Path(), r.ID, ".owner")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal("protected or recent bytes removed", p, err)
		}
	}
	if _, err := root.TrimGoCache(context.Background(), r, before.Digest, 0, authorize); !errors.Is(err, ErrChanged) {
		t.Fatal("changed plan accepted", err)
	}
}

func TestGoTrimRefusesTaskCachesAndEscapedEntries(t *testing.T) {
	root, r := ownedResource(t)
	if _, err := root.GoCachePath(r); !errors.Is(err, ErrUnsafe) {
		t.Fatal(err)
	}
	r.Owner.Kind, r.Class = "shared_go", taskresource.Cache
	path, err := root.GoCachePath(r)
	if err != nil {
		t.Fatal(err)
	}
	foreign := t.TempDir()
	if err := os.Symlink(foreign, filepath.Join(path, "ab")); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Snapshot(context.Background(), r); !errors.Is(err, ErrUnsafe) {
		t.Fatal("linked cache accepted", err)
	}
}

func TestSharedGoTrimCanReclaimReadOnlyModulesUnderPressure(t *testing.T) {
	root, r := ownedResource(t)
	r.Owner.Kind, r.Class = "shared_go", taskresource.Cache
	build, err := root.GoCachePath(r)
	if err != nil {
		t.Fatal(err)
	}
	mod := filepath.Join(filepath.Dir(build), "go-mod")
	version := filepath.Join(mod, "example.invalid", "module@v1.0.0")
	if err := os.MkdirAll(version, 0o700); err != nil {
		t.Fatal(err)
	}
	unknown := filepath.Join(mod, "keep-unknown")
	for _, path := range []string{filepath.Join(version, "go.mod"), unknown} {
		if err := os.WriteFile(path, []byte("module fixture"), 0o400); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(version, 0o500); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	before, err := root.Snapshot(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	authorizations := 0
	removed, err := root.TrimGoCache(ctx, r, before.Digest, 0, func() (bool, error) {
		authorizations++
		return true, nil
	})
	if err != nil || removed.Logical != int64(len("module fixture")) {
		t.Fatal(removed, err)
	}
	if authorizations != 1 {
		t.Fatalf("module-only trim requested %d authorizations, want 1", authorizations)
	}
	if _, err := os.Stat(version); !os.IsNotExist(err) {
		t.Fatal("read-only module was retained", err)
	}
	if raw, err := os.ReadFile(unknown); err != nil || string(raw) != "module fixture" {
		t.Fatal("unknown file was changed", err)
	}
	if _, err := root.GoCachePath(r); err != nil {
		t.Fatal("shared cache could not be reused", err)
	}
}

func TestSharedGoTrimLeavesReplacedModuleReadOnly(t *testing.T) {
	root, r := ownedResource(t)
	r.Owner.Kind, r.Class = "shared_go", taskresource.Cache
	build, err := root.GoCachePath(r)
	if err != nil {
		t.Fatal(err)
	}
	mod := filepath.Join(filepath.Dir(build), "go-mod")
	version := filepath.Join(mod, "example.invalid", "module@v1.0.0")
	if err := os.MkdirAll(filepath.Join(version, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(version, "nested", "go.mod"), []byte("module fixture"), 0o400); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(version, "nested"), version} {
		if err := os.Chmod(path, 0o500); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	before, err := root.Snapshot(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	movedParent := filepath.Join(mod, "moved")
	moved := filepath.Join(movedParent, filepath.Base(version))
	t.Cleanup(func() {
		for _, path := range []string{version, moved} {
			_ = os.Chmod(path, 0o700)
			_ = os.Chmod(filepath.Join(path, "nested"), 0o700)
		}
	})
	// Replace the reviewed entry after it has been opened and inspected.
	removed, err := root.TrimGoCache(ctx, r, before.Digest, 0, func() (bool, error) {
		if err := os.Rename(filepath.Dir(version), movedParent); err != nil {
			return false, err
		}
		if err := os.Mkdir(filepath.Dir(version), 0o700); err != nil {
			return false, err
		}
		return true, os.Mkdir(version, 0o500)
	})
	if !errors.Is(err, ErrChanged) || removed.Logical != 0 {
		t.Fatalf("trim after replacement = (%+v, %v), want ErrChanged and no deletion", removed, err)
	}
	for _, path := range []string{moved, filepath.Join(moved, "nested"), version} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o500 {
			t.Errorf("%s mode = %o, want 500", filepath.Base(path), mode)
		}
	}
}

func TestSharedGoOnlineTrimProtectsRecentSkipsConcurrentChangesAndIgnoresLinks(t *testing.T) {
	root, r := ownedResource(t)
	r.Owner.Kind, r.Class = "shared_go", taskresource.Cache
	build, err := root.GoCachePath(r)
	if err != nil {
		t.Fatal(err)
	}
	mod := filepath.Join(filepath.Dir(build), "go-mod")
	modFile := filepath.Join(mod, "keep.mod")
	if err := os.WriteFile(modFile, []byte("module data"), 0o600); err != nil {
		t.Fatal(err)
	}
	bucket := filepath.Join(build, "ab")
	if err := os.Mkdir(bucket, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old1 := filepath.Join(bucket, fmt.Sprintf("%064x-d", 1))
	old2 := filepath.Join(bucket, fmt.Sprintf("%064x-d", 2))
	hot := filepath.Join(bucket, fmt.Sprintf("%064x-d", 3))
	unknown := filepath.Join(bucket, "keep-unknown")
	foreignDir := t.TempDir()
	foreignFile := filepath.Join(foreignDir, "outside")
	if err := os.WriteFile(foreignFile, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreignFile, filepath.Join(bucket, fmt.Sprintf("%064x-a", 4))); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreignDir, filepath.Join(build, "cd")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{old1, old2, hot, unknown} {
		if err := os.WriteFile(p, []byte("0123456789abcdef"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tOld1 := now.Add(-4 * time.Hour)
	tOld2 := now.Add(-3 * time.Hour)
	tHot := now.Add(-30 * time.Minute)
	for p, mt := range map[string]time.Time{old1: tOld1, old2: tOld2, hot: tHot, unknown: tOld1} {
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}

	// Simulate a live build refreshing old1 (the very first candidate) into
	// the 2h protection window during authorize: old1 must be re-verified and
	// protected while old2 is trimmed.
	rep, err := root.TrimSharedGoBuildOnline(context.Background(), r, 1, 2*time.Hour, now, 1000, func() (bool, error) {
		if err := os.Chtimes(old1, now, now); err != nil {
			return false, err
		}
		return true, nil
	})
	if err != nil {
		t.Fatalf("online trim failed: %v", err)
	}
	if rep.RemovedFiles != 1 || rep.ProtectedFiles < 2 || rep.UnknownFiles < 3 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if _, err := os.Stat(old2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old2 should have been removed, err=%v", err)
	}
	for _, keep := range []string{old1, hot, unknown, modFile, foreignFile} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to remain: %v", keep, err)
		}
	}
}

func TestSharedGoOnlineTrimLowerBoundBehavior(t *testing.T) {
	root, r := ownedResource(t)
	r.Owner.Kind, r.Class = "shared_go", taskresource.Cache
	build, err := root.GoCachePath(r)
	if err != nil {
		t.Fatal(err)
	}
	bucket := filepath.Join(build, "01")
	if err := os.Mkdir(bucket, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	oldTime := now.Add(-5 * time.Hour)
	for i := 1; i <= 5; i++ {
		p := filepath.Join(bucket, fmt.Sprintf("%064x-d", i))
		if err := os.WriteFile(p, make([]byte, 4096), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}
	// When maxFiles=2 caps the scan below budget, LowerBound must refuse deletion.
	rep, err := root.TrimSharedGoBuildOnline(context.Background(), r, 1<<30, 2*time.Hour, now, 2, func() (bool, error) {
		t.Fatal("authorize must not be called when lower bound is under budget")
		return false, nil
	})
	if !errors.Is(err, ErrInventoryIncomplete) || !rep.LowerBound || rep.RemovedFiles != 0 {
		t.Fatalf("want ErrInventoryIncomplete lower bound under budget, got rep=%+v err=%v", rep, err)
	}
	// When maxFiles=2 caps the scan AND the lower bound already exceeds budget,
	// online trim must still reclaim the scanned old entries.
	rep, err = root.TrimSharedGoBuildOnline(context.Background(), r, 1, 2*time.Hour, now, 2, func() (bool, error) {
		return true, nil
	})
	if err != nil || !rep.LowerBound || rep.RemovedFiles != 2 {
		t.Fatalf("want lower-bound over-budget trim to remove 2 files, got rep=%+v err=%v", rep, err)
	}
}
