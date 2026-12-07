package projectsops

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// projectFixture lays out a repository, a linked worktree of it outside its
// tree, a subdirectory, and an unrelated repository, the way git writes them.
func projectFixture(t *testing.T) (repo, worktree, sub, other string) {
	t.Helper()
	root := t.TempDir()
	repo = filepath.Join(root, "repo")
	worktree = filepath.Join(root, "scratch", "feature")
	sub = filepath.Join(repo, "web", "console")
	other = filepath.Join(root, "other")
	admin := filepath.Join(repo, ".git", "worktrees", "feature")
	for _, dir := range []string{admin, worktree, sub, filepath.Join(other, ".git")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(worktree, ".git"), "gitdir: "+admin+"\n")
	write(filepath.Join(admin, "commondir"), "../..\n")
	return repo, worktree, sub, other
}

func TestProjectKeysAreHeldForAWhileAndBounded(t *testing.T) {
	repo, _, _, _ := projectFixture(t)
	at := time.Unix(1_000_000, 0)
	cache := projectKeyCache{now: func() time.Time { return at }}
	nested := filepath.Join(repo, "web", "console")
	first, _ := cache.key(nested)
	// The repository marker goes away: a held answer stands, a stale one is read again.
	if err := os.RemoveAll(filepath.Join(repo, ".git")); err != nil {
		t.Fatal(err)
	}
	if again, _ := cache.key(nested); again != first {
		t.Fatalf("a held answer was read again: %q then %q", first, again)
	}
	at = at.Add(projectKeyFresh)
	if fresh, _ := cache.key(nested); fresh == first {
		t.Fatalf("an answer older than %v was not read again: %q", projectKeyFresh, fresh)
	}
	for i := 0; i < ProjectKeyCacheLimit+5; i++ {
		at = at.Add(time.Millisecond)
		cache.key(fmt.Sprintf("/nowhere/%d", i))
	}
	reading := cache.Reading()
	if reading.Used != ProjectKeyCacheLimit || reading.Counters.Evicted != 6 {
		t.Fatalf("held %d, evicted %d; want %d held and 6 let go", reading.Used, reading.Counters.Evicted, ProjectKeyCacheLimit)
	}
	if _, held := cache.entries[nested]; held {
		t.Fatal("the answer read longest ago was kept past the limit")
	}
}

func TestSessionKeyCacheDoesNotInspectPersonalDirectories(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var cache projectKeyCache
	for _, name := range []string{"Desktop", "Documents", "Downloads", "Pictures", "Music", "Movies", "Library"} {
		if key, ok := cache.key(filepath.Join(home, name, "project")); ok || key != "" {
			t.Errorf("personal directory acquired a background key: %q", key)
		}
	}
	if len(cache.entries) != 0 {
		t.Fatal("personal directories reached the repository lookup cache")
	}
}
