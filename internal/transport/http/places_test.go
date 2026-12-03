package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// placesHome is a made-up home directory for the start places to read: a
// `~/.claude/projects` folder recording each of dirs, and each of dirs made.
//
// The temporary directory is a scratch root the places never offer, so the
// test's own tree is moved out from under it; otherwise every directory here
// would be refused for being temporary and none of the cases would be tested.
func placesHome(t *testing.T) string {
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
	return home
}

func TestExplicitPlaceIsListedWithoutAssistantHistory(t *testing.T) {
	home := placesHome(t)
	state := filepath.Join(home, ".config", "clawdline-next")
	dir := filepath.Join(home, "projects", "unopened")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	registry := projects.OpenPlaceRegistry(state)
	if _, err := registry.Add([]string{dir}, time.Unix(1_790_000_000, 0)); err != nil {
		t.Fatal(err)
	}

	s := &Server{cfg: config.Config{Dir: state}, icons: &icon.Registry{}}
	list := s.projectReaders().places.List(nil, 40)
	if len(list) != 1 || list[0].Path != dir {
		t.Fatalf("places = %#v, want the explicitly registered directory", list)
	}
	rec := httptest.NewRecorder()
	s.placesRoute(rec, httptest.NewRequest("GET", "/v1/places", nil))
	var answer struct {
		Places []struct {
			ID        string `json:"id"`
			ProjectID string `json:"projectId"`
		} `json:"places"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || rec.Code != 200 {
		t.Fatalf("places route = %d %s: %v", rec.Code, rec.Body.String(), err)
	}
	if len(answer.Places) != 1 || answer.Places[0].ProjectID == "" || answer.Places[0].ID == answer.Places[0].ProjectID {
		t.Fatalf("place and repository identities = %#v", answer.Places)
	}
	if _, err := s.projectReaders().lifecycle.Resolve(answer.Places[0].ProjectID); err != nil {
		t.Fatalf("registered Project cannot open repository detail: %v", err)
	}
}

func TestRegisterProjectIsImmediatelyInServingDaemonsPlaces(t *testing.T) {
	home := placesHome(t)
	state := filepath.Join(home, ".config", "clawdline-next")
	dir := filepath.Join(home, "projects", "new-app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: config.Config{Dir: state}, icons: &icon.Registry{}}
	post := httptest.NewRequest(http.MethodPost, "/v1/places", strings.NewReader(`{"paths":["`+dir+`"]}`))
	post = post.WithContext(context.WithValue(post.Context(), accessKey{}, access{machine: true}))
	response := httptest.NewRecorder()
	s.placesRoute(response, post)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), dir) {
		t.Fatalf("registration = %d %s", response.Code, response.Body.String())
	}
	visible := httptest.NewRecorder()
	s.placesRoute(visible, httptest.NewRequest(http.MethodGet, "/v1/places", nil))
	if visible.Code != http.StatusOK || !strings.Contains(visible.Body.String(), dir) {
		t.Fatalf("start places after registration = %d %s", visible.Code, visible.Body.String())
	}
	blocked := httptest.NewRecorder()
	s.placesRoute(blocked, httptest.NewRequest(http.MethodDelete, "/v1/places", strings.NewReader(`{"paths":["`+dir+`"]}`)))
	if blocked.Code != http.StatusForbidden {
		t.Fatalf("unprivileged removal = %d", blocked.Code)
	}
	rows, err := s.projectReaders().registry.List()
	if err != nil || len(rows) != 1 || rows[0].Path != dir {
		t.Fatalf("registry after blocked removal = %#v, %v", rows, err)
	}
}

func TestNewSessionListsProjectsByLatestSessionUse(t *testing.T) {
	home := placesHome(t)
	state := filepath.Join(home, ".config", "clawdline-next")
	projectsDir := filepath.Join(home, "projects")
	opened := filepath.Join(projectsDir, "just-opened")
	active := filepath.Join(projectsDir, "active")
	history := filepath.Join(projectsDir, "previously-used")
	idle := filepath.Join(projectsDir, "still-open")
	unused := filepath.Join(projectsDir, "newly-registered")
	never := filepath.Join(projectsDir, "never-opened")
	now := time.Now()
	for _, dir := range []string{opened, active, idle, unused, never} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	recordPlace(t, home, history)
	slug, _ := transcript.ClaudeProjectSlugs(history)
	historyFile := filepath.Join(home, ".claude", "projects", slug, "c6000001-0000-4000-8000-000000000001.jsonl")
	historyAt := now.Add(-2 * time.Hour)
	if err := os.Chtimes(historyFile, historyAt, historyAt); err != nil {
		t.Fatal(err)
	}
	registry := projects.OpenPlaceRegistry(state)
	if _, err := registry.Add([]string{active, idle, history, never}, now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Add([]string{opened, unused}, now); err != nil {
		t.Fatal(err)
	}
	current := session.Inventory{Complete: true, Provenance: "fixture", Sessions: []session.Session{
		{ID: "idle", Assistant: session.AssistantClaude, CWD: idle, ExpectedStart: now.Add(-12 * time.Hour)},
		{ID: "active", Assistant: session.AssistantCodex, CWD: active, ExpectedStart: now.Add(-12 * time.Hour),
			Activity: session.Activity{At: now.Add(-time.Hour)}},
		{ID: "opened", Assistant: session.AssistantClaude, CWD: opened, ExpectedStart: now.Add(-time.Minute),
			Activity: session.Activity{At: now.Add(-24 * time.Hour)}},
		{ID: "shell", CWD: never, ExpectedStart: now},
	}}
	readings := app.NewInventoryReading(func(context.Context) session.Inventory { return current }, time.Minute)
	readings.Fresh(context.Background())
	s := &Server{cfg: config.Config{Dir: state}, icons: &icon.Registry{}, readings: readings}
	response := httptest.NewRecorder()
	s.placesRoute(response, httptest.NewRequest("GET", "/v1/places", nil))
	var answer contract.StartPlaceList
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil || response.Code != http.StatusOK || answer.ProjectCatalog == nil {
		t.Fatalf("places route = %d %s: %v", response.Code, response.Body.String(), err)
	}
	var got []string
	for _, choice := range answer.ProjectCatalog.Places {
		got = append(got, filepath.Base(choice.Path))
	}
	want := []string{"just-opened", "active", "previously-used", "still-open", "newly-registered", "never-opened"}
	if !slices.Equal(got, want) {
		t.Fatalf("new Session project order = %q, want %q", got, want)
	}
}

func TestRemoveProjectHidesRecordedAndLivePlaceUntilReadded(t *testing.T) {
	home := placesHome(t)
	state := filepath.Join(home, ".config", "clawdline-next")
	dir := filepath.Join(home, "projects", "recorded")
	recordPlace(t, home, dir)
	s := &Server{cfg: config.Config{Dir: state}, icons: &icon.Registry{}}
	read := func() []projects.Place { return s.projectReaders().places.List([]string{dir}, 40) }
	if len(read()) != 1 {
		t.Fatalf("recorded place absent before remove: %#v", read())
	}
	request := httptest.NewRequest(http.MethodDelete, "/v1/places", strings.NewReader(`{"paths":["`+dir+`"]}`))
	request = request.WithContext(context.WithValue(request.Context(), accessKey{}, access{verdict: auth.Verdict{Allowed: true, Caps: auth.NewCaps(auth.Read, auth.Send)}}))
	response := httptest.NewRecorder()
	s.placesRoute(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("remove = %d %s", response.Code, response.Body.String())
	}
	if len(read()) != 0 {
		t.Fatalf("removed place restored by history or live session: %#v", read())
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("directory removed: %v", err)
	}
	if _, err := s.projectReaders().registry.Add([]string{dir}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(read()) != 1 {
		t.Fatalf("place absent after add: %#v", read())
	}
}

func TestMachineWorkspaceIsExcludedFromRecordedAndLivePlaces(t *testing.T) {
	home := placesHome(t)
	state := filepath.Join(home, ".config", "clawdline-next")
	machine := projects.MachineWorkspace(state)
	project := filepath.Join(home, "code", "ordinary")
	for _, dir := range []string{machine, project} {
		recordPlace(t, home, dir)
	}
	s := &Server{cfg: config.Config{Dir: state}, broker: &orchestrator.Broker{Dir: state}, icons: &icon.Registry{}}
	for _, live := range [][]string{nil, {machine, project}} {
		listed := s.projectReaders().places.List(live, 40)
		if len(listed) != 1 || listed[0].Path != project {
			t.Fatalf("recorded/live machine workspace became a Project: %#v", listed)
		}
	}
}

// recordPlace makes dir and a Claude Code transcript folder that names it, the
// way `claude` leaves one behind after running there.
func recordPlace(t *testing.T, home, dir string) {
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

// The start sheet ("open a session"), the Projects catalog and the schedules
// all list the places this server's readers build. A checkout a Clawdline
// broker made for a child is not a project somebody keeps: the one this
// daemon made under its own state directory, and one the Swift app left under
// its own, are both kept off that list, whether they are known from a
// transcript folder or from a session running in them right now.
//
// The judgment is where a directory is, not what it is called: a project the
// person keeps in a directory named `worktrees`, even one shaped exactly like
// a broker's `<slug>/<task id>`, is still offered.
func TestBrokerCheckoutsAreNotOfferedAsPlaces(t *testing.T) {
	home := placesHome(t)
	state := filepath.Join(home, ".config", "clawdline-next")
	const slug, task = "repo-11111111", "c6000002-0000-4000-8000-000000000002"
	fresh := filepath.Join(state, "worktrees", slug, task)
	legacy := filepath.Join(home, "Library", "Application Support", "Clawdline", "worktrees", slug, task)
	kept := filepath.Join(home, "code", "worktrees", "foodblogs")
	lookalike := filepath.Join(home, "src", "worktrees", slug, task)
	for _, dir := range []string{fresh, legacy, kept, lookalike} {
		recordPlace(t, home, dir)
	}

	s := &Server{cfg: config.Config{Dir: state}, broker: &orchestrator.Broker{Dir: state}, icons: &icon.Registry{}}
	for _, live := range [][]string{nil, {fresh, legacy, kept, lookalike}} {
		listed := map[string]bool{}
		for _, p := range s.projectReaders().places.List(live, 40) {
			listed[p.Path] = true
		}
		for name, dir := range map[string]string{"this daemon's checkout": fresh, "the Swift app's checkout": legacy} {
			if listed[dir] {
				t.Errorf("%s is offered as a place (live %d): %s", name, len(live), dir)
			}
		}
		for name, dir := range map[string]string{"a project in a directory named worktrees": kept,
			"a project shaped like a checkout, elsewhere": lookalike} {
			if !listed[dir] {
				t.Errorf("%s is not offered (live %d): %s", name, len(live), dir)
			}
		}
	}
}

// A schedule moved to this machine finds its project by the repository the
// place clones (docs/schedules.md), so the list a Cloud `places` op relays
// carries it — and says "" for a folder that clones nothing, so an older
// daemon, which sends no key at all, can be told apart.
func TestPlacesNameTheRepositoryTheyClone(t *testing.T) {
	home := placesHome(t)
	state := filepath.Join(home, ".config", "clawdline-next")
	cloned := filepath.Join(home, "projects", "cloned")
	plain := filepath.Join(home, "projects", "plain")
	for _, dir := range []string{filepath.Join(cloned, ".git"), plain} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitConfig := "[remote \"origin\"]\n\turl = https://example.com/Team/Tool.git\n"
	if err := os.WriteFile(filepath.Join(cloned, ".git", "config"), []byte(gitConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	registry := projects.OpenPlaceRegistry(state)
	if _, err := registry.Add([]string{cloned, plain}, time.Unix(1_790_000_000, 0)); err != nil {
		t.Fatal(err)
	}

	s := &Server{cfg: config.Config{Dir: state}, broker: &orchestrator.Broker{Dir: state}, icons: &icon.Registry{}}
	rec := httptest.NewRecorder()
	s.placesRoute(rec, httptest.NewRequest("GET", "/v1/places", nil))
	var answer struct {
		Places []map[string]any `json:"places"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body.String(), err)
	}
	repos := map[string]any{}
	for _, p := range answer.Places {
		repos[p["path"].(string)] = p["repo"]
		setup, ok := p["setup"].(map[string]any)
		if !ok || setup["icon"] == nil || setup["deploy"] == nil || setup["servers"] == nil || setup["sync"] == nil {
			t.Errorf("%v setup = %#v", p["path"], p["setup"])
		}
	}
	if repos[cloned] != "example.com/team/tool" {
		t.Errorf("the clone answered repo %v", repos[cloned])
	}
	if got, present := repos[plain]; !present || got != "" {
		t.Errorf("the plain folder answered repo %v (listed: %v)", got, present)
	}
}

func TestSavedPersonalProjectListDefersMetadataUntilSelected(t *testing.T) {
	home := placesHome(t)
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
	s := &Server{cfg: config.Config{Dir: state}, icons: &icon.Registry{}}
	readers := s.projectReaders()
	readers.repos = projects.NewRepoLookup(func(string) string { t.Error("list started a repository lookup"); return "" })
	readers.setups = newSetupLookup(func(string, string, icon.Source) *contract.ProjectSetup {
		t.Error("list started a setup lookup")
		return nil
	})
	rec := httptest.NewRecorder()
	s.placesRoute(rec, httptest.NewRequest(http.MethodGet, "/v1/places", nil))
	var reply contract.StartPlaceList
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != 200 {
		t.Fatalf("list: %d %s: %v", rec.Code, rec.Body, err)
	}
	if len(reply.Places) != 1 || reply.Places[0].Path != path || reply.Places[0].Setup != nil || reply.Places[0].Repo != "" || reply.Places[0].ProjectID != projects.ProjectID(path) {
		t.Fatalf("saved row was lost or enriched eagerly: %+v", reply)
	}
	if entries, _ := readers.repos.Counts(); entries != 0 {
		t.Fatalf("repository work was queued: %d", entries)
	}
	if entries, _ := readers.setups.Counts(); entries != 0 {
		t.Fatalf("setup work was queued: %d", entries)
	}
	identity, err := readers.lifecycle.Resolve(projects.ProjectID(path))
	if err != nil || identity.CanonicalPath != path {
		t.Fatalf("explicit worktree identity blocked: %+v %v", identity, err)
	}
	// The Project catalog also keeps a saved selection visible without walking
	// every saved cwd. Resolving that exact choice is a separate explicit read.
	catalog := s.workV2Projects(context.Background())
	if row, ok := catalog[projects.PlaceID(path)]; !ok || row.Path != path {
		t.Fatalf("catalog lost saved choice: %v", catalog)
	}
	selected, ok := s.workV2Project(context.Background(), projects.PlaceID(path))
	if !ok || selected.Path != path {
		t.Fatalf("selected Project could not be resolved: %+v", selected)
	}
	if got := projects.OriginRepo(selected.Path); got != "github.com/example/selected-project" {
		t.Fatalf("explicit repository read blocked: %q", got)
	}
}
