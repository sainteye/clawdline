package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/config"
)

// placesHome is a made-up home directory for the start places to read: a
// `~/.claude/projects` folder recording each of dirs, and each of dirs made.
//
// The temporary directory is a scratch root the places never offer, so the
// test's own tree is moved out from under it; otherwise every directory here
// would be refused for being temporary and none of the cases would be tested.
func intProvPlacesHome(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if base == "/tmp" || strings.HasPrefix(base, "/tmp/") || strings.HasPrefix(base, "/private/tmp/") {
		t.Skip("the temporary directory is under /tmp, which the places never offer")
	}
	t.Setenv("TMPDIR", filepath.Join(base, "scratch"))
	home := filepath.Join(base, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

// recordPlace makes dir and a Claude Code transcript folder that names it, the
// way `claude` leaves one behind after running there.
func intProvRecordPlace(t *testing.T, home, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	slug, _ := transcript.ClaudeProjectSlugs(dir)
	folder := filepath.Join(home, ".claude", "projects", slug)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	line, err := json.Marshal(map[string]string{"type": "user", "cwd": dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "c6000001-0000-4000-8000-000000000001.jsonl"), append(line, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBoardCatalogResolvesTheSelectedPersonalProject(t *testing.T) {
	home := intProvPlacesHome(t)
	state := filepath.Join(home, ".config", "clawdline-next")
	path := filepath.Join(home, "Documents", "selected-project")
	admin := filepath.Join(path, ".git")
	if err := os.MkdirAll(admin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(admin, "config"), []byte("[remote \"origin\"]\nurl = https://github.com/example/selected-project.git\n"), 0600); err != nil {
		t.Fatal(err)
	}
	registry := projects.OpenPlaceRegistry(state)
	rows, err := registry.Add([]string{path}, time.Unix(1790000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	path = rows[0].Path
	s := intProvNew(t, config.Config{Dir: state})

	// The Project catalog also keeps a saved selection visible without walking
	// every saved cwd. Resolving that exact choice is a separate explicit read.
	catalog := workV2Projects(s, context.Background())
	if row, ok := catalog[projects.PlaceID(path)]; !ok || row.Path != path {
		t.Fatalf("catalog lost saved choice: %v", catalog)
	}
	selected, ok := workV2Project(s, context.Background(), projects.PlaceID(path))
	if !ok || selected.Path != path {
		t.Fatalf("selected Project could not be resolved: %+v", selected)
	}
	if got := projects.OriginRepo(selected.Path); got != "github.com/example/selected-project" {
		t.Fatalf("explicit repository read blocked: %q", got)
	}
}
