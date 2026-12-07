package projectsops

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// projectReaders are built on first use and kept, because each one caches: the
// places remember which folder stands for which directory, and the
// lifecycle's plain read answers from the observation a refresh made.
type projectReaders struct {
	places    *projects.Places
	repos     *projects.RepoLookup
	setups    *setupLookup
	registry  *projects.PlaceRegistry
	lifecycle *projects.Lifecycle
	// busy bounds queued and running worktree lifecycle requests.
	busy chan struct{}
}

func (s *Service) projectReaders() *projectReaders {
	s.readersOnce.Do(func() { s.readers = s.newProjectReaders() })
	return s.readers
}

func (s *Service) newProjectReaders() *projectReaders {
	own := ""
	if s.runtime.ManagedWorktreeRoot != nil {
		own = s.runtime.ManagedWorktreeRoot()
	}
	managed := projects.ManagedWorktreeRoots(own)
	registry := projects.OpenPlaceRegistry(s.stateDir, httptransport.LegacyStateDirs()...)
	registry.SetLimit(httptransport.CapacityLimit(capacity.PlacesRegistered))
	places := projects.NewPlaces(s.icons.Label, managed)
	places.MachineStateDir = s.stateDir
	places.Registered = registry.List
	if s.stateDir != "" {
		places.Hidden = registry.Hidden
	}
	r := &projectReaders{
		places:   places,
		repos:    projects.NewRepoLookup(projects.OriginRepo),
		setups:   newSetupLookup(s.projectSetup),
		registry: registry,
		busy:     make(chan struct{}, 4),
	}
	r.lifecycle = projects.NewLifecycle(projects.Ports{
		ManagedWorktreeRoots: managed,
		ProjectDirectories: func() []string {
			dirs := projects.RegistryPaths()
			if rows, err := registry.List(); err == nil {
				for _, row := range rows {
					dirs = append(dirs, row.Path)
				}
			}
			for _, place := range places.List(s.liveDirectories(context.Background()), 40) {
				dirs = append(dirs, place.Path)
				if place.ProjectKey != "" {
					dirs = append(dirs, place.ProjectKey)
				}
			}
			if s.runtime.TaskProjectDirs != nil {
				dirs = append(dirs, s.runtime.TaskProjectDirs()...)
			}
			return dirs
		},
		Tasks: s.runtime.TaskEvidence,
		Live:  func() projects.LiveEvidence { return s.liveEvidence(context.Background()) },
	})
	return r
}

// LiveProjectSessions returns current assistant sessions outside the machine workspace.
func (s *Service) LiveProjectSessions(ctx context.Context) session.Inventory {
	if s.runtime.ReadInventory == nil {
		return session.Inventory{}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	inv := s.runtime.ReadInventory(ctx)
	var rows []session.Session
	for _, item := range inv.Sessions {
		if item.IsAssistant() && item.CWD != "" && !projects.IsMachineWorkspace(s.stateDir, item.CWD) {
			rows = append(rows, item)
		}
	}
	inv.Sessions = rows
	return inv
}

// liveEvidence is the lifecycle's Live port: every assistant session's
// directory, and whether the reading was complete.
func (s *Service) liveEvidence(ctx context.Context) projects.LiveEvidence {
	inv := s.LiveProjectSessions(ctx)
	out := projects.LiveEvidence{Complete: inv.Complete, ObservedAt: inv.ObservedAt}
	for _, item := range inv.Sessions {
		out.Sessions = append(out.Sessions, projects.LiveSession{TerminalID: item.ID,
			ConversationID: item.ConversationID, CWD: item.CWD})
	}
	return out
}

func (s *Service) liveDirectories(ctx context.Context) []string {
	var cwds []string
	for _, l := range s.LiveProjectSessions(ctx).Sessions {
		cwds = append(cwds, l.CWD)
	}
	return cwds
}

// AvailableAssistants lists installed launch providers, with availability left to each provider.
func (s *Service) AvailableAssistants() []contract.StartAssistant {
	found := func(name string) bool {
		if _, err := exec.LookPath(name); err == nil {
			return true
		}
		home, _ := os.UserHomeDir()
		for _, dir := range []string{home + "/.local/bin", home + "/.claude/local", "/opt/homebrew/bin", "/usr/local/bin"} {
			if st, err := os.Stat(filepath.Join(dir, name)); err == nil && !st.IsDir() {
				return true
			}
		}
		return false
	}
	out := []contract.StartAssistant{}
	for _, a := range []struct{ id, label string }{{"claude", "Claude Code"}, {"codex", "Codex"}} {
		if found(a.id) {
			out = append(out, contract.StartAssistant{ID: a.id, Label: a.label,
				Availability: contract.StartAvailabilityUnknown,
				// A Codex schedule's runs can leave Codex's list (docs/schedules.md).
				ScheduleArchive: a.id == projects.AssistantCodex})
		}
	}
	if s.runtime.OtherStartAssistants != nil {
		out = append(out, s.runtime.OtherStartAssistants()...)
	}
	return out
}

type registeredProjectChoice struct {
	projects.RegisteredPlace
	ID    string
	Label string
}

// ProjectRegistrySnapshot contains registered Projects and their hidden directories.
type ProjectRegistrySnapshot struct {
	Choices []registeredProjectChoice
	Hidden  []string
}

var (
	// ErrAmbiguousRegisteredProject identifies a collision between saved launch IDs.
	ErrAmbiguousRegisteredProject = errors.New("registered Projects share a launch id")
	// ErrInvalidRegisteredLabel identifies a saved label the catalog cannot serve.
	ErrInvalidRegisteredLabel = errors.New("invalid registered Project label")
)

// ValidProjectLabel reports whether a label can be returned in the Project catalog.
func ValidProjectLabel(label string) bool {
	return utf8.ValidString(label) && strings.TrimSpace(label) != "" && !strings.ContainsFunc(label, unicode.IsControl)
}

func (s *Service) readProjectRegistry() (ProjectRegistrySnapshot, error) {
	return ReadProjectRegistry(s.projectReaders().registry, s.icons.Label)
}

// ReadProjectRegistry returns the same registered Project snapshot for other daemon modules.
func ReadProjectRegistry(registry *projects.PlaceRegistry, labelOf func(string) string) (ProjectRegistrySnapshot, error) {
	rows, hidden, err := registry.Snapshot()
	if err != nil {
		return ProjectRegistrySnapshot{}, err
	}
	if int64(len(rows)) > httptransport.CapacityLimit(capacity.PlacesRegistered) {
		return ProjectRegistrySnapshot{}, projects.ErrPlaceRegistryFull
	}
	choices := make([]registeredProjectChoice, 0, len(rows))
	ids := make(map[string]bool, len(rows))
	for _, row := range rows {
		id := projects.PlaceID(row.Path)
		if ids[id] {
			return ProjectRegistrySnapshot{}, ErrAmbiguousRegisteredProject
		}
		ids[id] = true
		label := labelOf(row.Path)
		if strings.TrimSpace(label) == "" {
			label = filepath.Base(row.Path)
		}
		if !ValidProjectLabel(label) {
			return ProjectRegistrySnapshot{}, ErrInvalidRegisteredLabel
		}
		choices = append(choices, registeredProjectChoice{RegisteredPlace: row, ID: id, Label: label})
	}
	sort.Slice(choices, func(i, j int) bool { return choices[i].ID < choices[j].ID })
	sort.Strings(hidden)
	return ProjectRegistrySnapshot{Choices: choices, Hidden: hidden}, nil
}

// ProjectCatalogChoices keeps the launch IDs and labels of registered Projects. Recent directories that
// the places reader already admitted can be launched as Sessions and require
// explicit registration before they can be selected as Bot targets.
func ProjectCatalogChoices(registry ProjectRegistrySnapshot, recent []projects.Place) []contract.RegisteredProjectChoice {
	registered := append([]registeredProjectChoice(nil), registry.Choices...)
	sort.Slice(registered, func(i, j int) bool {
		if registered[i].AddedAt != registered[j].AddedAt {
			return registered[i].AddedAt > registered[j].AddedAt
		}
		return registered[i].Path < registered[j].Path
	})
	out := make([]contract.RegisteredProjectChoice, 0, len(registered)+len(recent))
	seen := make(map[string]bool, len(registered)+len(recent))
	excluded := make(map[string]bool, len(registered)+len(registry.Hidden))
	for _, hidden := range registry.Hidden {
		excluded[projects.PlaceDirectoryKey(hidden)] = true
	}
	for _, choice := range registered {
		row := contract.RegisteredProjectChoice{ID: choice.ID, Label: choice.Label, Path: choice.Path}
		if choice.ProjectKey != "" {
			row.ProjectID = projects.ProjectID(choice.ProjectKey)
		}
		out = append(out, row)
		seen[choice.ID] = true
		excluded[projects.PlaceDirectoryKey(choice.Path)] = true
	}
	for _, place := range recent {
		directory := projects.PlaceDirectoryKey(place.Path)
		if seen[place.ID] || excluded[directory] || !utf8.ValidString(place.Path) {
			continue
		}
		label := place.Label
		if !ValidProjectLabel(label) {
			label = filepath.Base(place.Path)
		}
		if !ValidProjectLabel(label) {
			continue
		}
		out = append(out, contract.RegisteredProjectChoice{ID: place.ID, Label: label, Path: place.Path,
			Eligibility: contract.ProjectEligibilityNotRegistered})
		seen[place.ID] = true
		excluded[directory] = true
	}
	return out
}

func (s *Service) sessionProjectCatalog(list, history []projects.Place, live []session.Session) *contract.RegisteredProjectCatalog {
	if s.projectReaders().places.Fixture != nil {
		return &contract.RegisteredProjectCatalog{Places: ProjectCatalogChoices(ProjectRegistrySnapshot{}, list)}
	}
	registry, err := s.readProjectRegistry()
	if err != nil {
		return &contract.RegisteredProjectCatalog{Places: []contract.RegisteredProjectChoice{}, Unavailable: true}
	}

	choices := ProjectCatalogChoices(registry, list)
	latest := make(map[string]time.Time, len(choices))
	paths := make([]string, 0, len(choices))
	for _, choice := range choices {
		paths = append(paths, choice.Path)
		latest[projects.PlaceDirectoryKey(choice.Path)] = time.Time{}
	}
	note := func(path string, at time.Time) {
		key := projects.PlaceDirectoryKey(path)
		if previous, ok := latest[key]; ok && at.After(previous) {
			latest[key] = at
		}
	}
	for _, place := range history {
		note(place.Path, place.At)
	}
	if s.runtime.VisitProjectActivity != nil {
		s.runtime.VisitProjectActivity(paths, note)
	}
	for _, row := range live {
		if _, ok := latest[projects.PlaceDirectoryKey(row.CWD)]; !ok {
			continue
		}
		if row.Activity.Known() {
			note(row.CWD, row.Activity.At)
		}
		started := row.ExpectedStart
		if started.IsZero() && row.Observation.Freshness == session.FreshnessCurrent {
			started = ownrecords.ProcessStart(row.PID)
			if started.After(row.Observation.ObservedAt) {
				// The PID can have been reused since the inventory was read.
				started = time.Time{}
			}
		}
		note(row.CWD, started)
	}
	sort.SliceStable(choices, func(i, j int) bool {
		return latest[projects.PlaceDirectoryKey(choices[i].Path)].After(latest[projects.PlaceDirectoryKey(choices[j].Path)])
	})
	return &contract.RegisteredProjectCatalog{Places: choices}
}

// ListProjectPlaces lists the same catalog used by the Session picker.
func (s *Service) ListProjectPlaces(live []string, limit int) []projects.Place {
	return s.projectReaders().places.List(live, limit)
}

// RegisteredPlaceForStart resolves a selected saved place without rescanning history.
func (s *Service) RegisteredPlaceForStart(id string) (projects.Place, bool) {
	return s.projectReaders().places.RegisteredForStart(id)
}

// ProjectRegistry returns the machine's saved places shared by Session and Bot pickers.
func (s *Service) ProjectRegistry() *projects.PlaceRegistry {
	return s.projectReaders().registry
}

func (s *Service) placeRoute(w http.ResponseWriter, r *http.Request) {
	if s.runtime.PlaceRoute != nil {
		s.runtime.PlaceRoute(w, r)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}

func (s *Service) placesRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost || r.Method == http.MethodDelete || r.URL.Query().Get("registered") == "1" {
		s.registeredPlacesRoute(w, r)
		return
	}
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return
	}
	if err := s.icons.Refresh(); err != nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "icon_store_unavailable", "Project icons could not be read.")
		return
	}
	readers := s.projectReaders()
	live := s.LiveProjectSessions(r.Context()).Sessions
	cwds := make([]string, 0, len(live))
	for _, row := range live {
		cwds = append(cwds, row.CWD)
	}
	list, history := readers.places.ListWithHistory(cwds, 40)
	var inspectable []projects.Place
	for _, p := range list {
		if projects.MayInspectInBackground(p.Path) {
			inspectable = append(inspectable, p)
		}
	}
	repos := readers.repos.Resolve(inspectable)
	keys := make([]setupLookupKey, 0, len(list))
	icons := make(map[string]icon.Grid, len(list))
	sources := make(map[string]icon.Source, len(list))
	for _, p := range list {
		grid, source := s.icons.Resolve(p.Path)
		icons[p.Path] = grid
		// Setup measures Project identity, not whether a fallback was saved.
		// Normalize before the cache key so replacing artwork takes effect now.
		if icon.IsDefaultCreature(grid) {
			source = icon.SourceGenerated
		}
		sources[p.Path] = source
		if projects.MayInspectInBackground(p.Path) {
			keys = append(keys, setupLookupKey{path: p.Path, repo: repos[p.Path], icon: source})
		}
	}
	setups := readers.setups.Resolve(keys)
	out := contract.StartPlaceList{At: time.Now().Unix(), Assistants: s.AvailableAssistants(),
		Places: make([]contract.StartPlace, 0, len(list)), ProjectCatalog: s.sessionProjectCatalog(list, history, live)}
	for _, p := range list {
		// `repo` is what a schedule moving here from another machine finds its
		// project by (docs/schedules.md): the id is a digest of this path.
		repo := repos[p.Path]
		grid := icons[p.Path]
		var projectID string
		if p.ProjectKey != "" {
			projectID = projects.ProjectID(p.ProjectKey)
		}
		if projects.MayInspectInBackground(p.Path) {
			if canonical, ok := projects.CanonicalProjectKey(p.Path); ok {
				projectID = projects.ProjectID(canonical)
			}
		}
		out.Places = append(out.Places, contract.StartPlace{ID: p.ID, Label: p.Label, Path: p.Path,
			At: p.At.Unix(), Icon: daemonports.WireIcon(grid), Repo: repo, ProjectID: projectID,
			Setup: setups[setupLookupKey{path: p.Path, repo: repo, icon: sources[p.Path]}]})
	}
	httptransport.WriteJSON(w, out)
}

// registeredPlacesRoute keeps the CLI's explicit list in the same daemon
// whose start sheet reads GET /v1/places. A write never silently falls back to
// a second state directory when the daemon cannot be reached.
func (s *Service) registeredPlacesRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.MachineAuthed(r) && !((r.Method == http.MethodDelete || r.Method == http.MethodPost) && httptransport.MaySend(r)) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "machine_required", "Only this machine may change its registered Projects.")
		return
	}
	registry := s.projectReaders().registry
	var rows []projects.RegisteredPlace
	var addedIDs []string
	var err error
	switch r.Method {
	case http.MethodGet:
		rows, err = registry.List()
	case http.MethodPost, http.MethodDelete:
		var body struct {
			Paths []string `json:"paths"`
		}
		dec := json.NewDecoder(r.Body)
		if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || len(body.Paths) == 0 {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_project_paths", "Supply one JSON object with paths to existing directories.")
			return
		}
		if r.Method == http.MethodPost {
			rows, addedIDs, err = registry.AddWithIDs(body.Paths, time.Now())
		} else {
			rows, err = registry.Remove(body.Paths)
		}
	default:
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET, POST or DELETE only")
		return
	}
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusUnprocessableEntity, "project_registry_failed", err.Error())
		return
	}
	places := make([]contract.RegisteredPlaceRecord, 0, len(rows))
	for _, row := range rows {
		places = append(places, contract.RegisteredPlaceRecord{Path: row.Path, AddedAt: row.AddedAt, ProjectKey: row.ProjectKey})
	}
	httptransport.WriteJSON(w, contract.PlaceRegistryAnswer{Registered: true, Places: places, AddedPlaceIds: addedIDs})
}

// projectCatalogRoute is the catalog half of ProjectBoardIntegration's
// materializeReadModel: the store's Projects, each joined to the start place
// that resolves to it, start places first in their own order.
func (s *Service) projectCatalogRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return
	}
	if err := s.icons.Refresh(); err != nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "icon_store_unavailable", "Project icons could not be read.")
		return
	}
	// The catalog's projects were the retired Swift app's Board store, which
	// is no longer read (docs/cutover.md §7): known, and it adds no projects.
	// This is the answer that store gave when it was switched off (cutover
	// B1).
	catalog := contract.ProjectCatalog{
		SchemaVersion: 1,
		Projects:      []contract.CatalogProject{},
		Source:        contract.CatalogSource{Ingestion: contract.CatalogIngestion{Status: "unknown"}},
		ReadState:     contract.CatalogReadState{Status: contract.CatalogReadStatusReady},
		Available:     true,
		Mode:          "standard",
	}
	httptransport.WriteJSON(w, contract.ProjectCatalogAnswer{At: time.Now().Unix(), Catalog: catalog})
}

// projectsRoute reads worktrees, refreshes the observation, and removes one
// freshly verified landed checkout on a person's explicit request.
func (s *Service) projectsRoute(w http.ResponseWriter, r *http.Request) {
	// The string the mux dispatched by, split before anything is decoded, so
	// this route and the gate's `machineScoped` read the same shape
	// (routePath, gate.go).
	parts := strings.Split(strings.TrimPrefix(httptransport.RoutePath(r), "/v1/projects/"), "/")
	for i, part := range parts {
		parts[i] = httptransport.DecodeSegment(part)
	}
	if s.handleProjectSubroute(w, r, parts) {
		return
	}
	if len(parts) >= 2 && parts[0] != "" && parts[1] == "files" && len(parts) <= 3 {
		id := ""
		if len(parts) == 3 {
			id = parts[2]
		}
		s.projectFilesRoute(w, r, parts[0], id)
		return
	}
	if len(parts) >= 2 && parts[0] != "" && parts[1] == "tree" &&
		(len(parts) == 2 || len(parts) == 3 && parts[2] == "file") {
		s.projectTreeRoute(w, r, parts[0], len(parts) == 3)
		return
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "antigravity-consent" && s.runtime.AntigravityConsent != nil {
		s.runtime.AntigravityConsent(w, r, parts[0])
		return
	}
	if len(parts) == 3 && parts[0] != "" && parts[1] == "worktrees" && strings.HasPrefix(parts[2], "wt-") {
		s.removeWorktreeRoute(w, r, parts[0], parts[2])
		return
	}
	if len(parts) < 2 || parts[0] == "" || parts[1] != "worktrees" || len(parts) > 3 ||
		(len(parts) == 3 && parts[2] != "refresh") {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	refresh := len(parts) == 3
	want := http.MethodGet
	if refresh {
		want = http.MethodPost
	}
	if r.Method != want {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", want+" only")
		return
	}
	if r.URL.RawQuery != "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Worktree lifecycle routes take no query fields.")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024+1))
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The body could not be read.")
		return
	}
	if len(body) > 16*1024 {
		httptransport.WriteRefusal(w, http.StatusRequestEntityTooLarge, "body_too_large", "A worktree lifecycle body is at most 16 KiB.")
		return
	}
	if !refresh && len(body) > 0 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "This route takes no body.")
		return
	}
	if refresh && len(body) > 0 {
		var fields map[string]json.RawMessage
		if json.Unmarshal(body, &fields) != nil {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The body must be one JSON object.")
			return
		}
		if len(fields) > 0 {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "A refresh takes an empty body.")
			return
		}
	}
	readers := s.projectReaders()
	var snap *projects.Snapshot
	if refresh {
		select {
		case readers.busy <- struct{}{}:
		default:
			httptransport.WriteRefusal(w, http.StatusTooManyRequests, "worktree_lifecycle_busy",
				"Worktree lifecycle work is already queued on this machine; try again shortly.")
			return
		}
		snap, err = readers.lifecycle.Refresh(parts[0])
		<-readers.busy
	} else {
		snap, err = readers.lifecycle.Snapshot(parts[0])
	}
	var refusal *projects.Refusal
	if errors.As(err, &refusal) {
		httptransport.WriteRefusal(w, refusal.Status, refusal.Code, refusal.Message)
		return
	}
	if err != nil {
		httptransport.WriteRawRefusal(w, http.StatusInternalServerError, "worktree_lifecycle_failed", err.Error())
		return
	}
	httptransport.WriteJSON(w, struct {
		Snapshot *projects.Snapshot `json:"projectWorktreeLifecycle"`
	}{snap})
}

func (s *Service) removeWorktreeRoute(w http.ResponseWriter, r *http.Request, projectID, worktreeID string) {
	if r.Method != http.MethodDelete {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "DELETE only")
		return
	}
	if !httptransport.MaySend(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "send_required", "Deleting a worktree requires send access to this machine.")
		return
	}
	if r.URL.RawQuery != "" || r.ContentLength > 0 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Worktree removal takes no query or body.")
		return
	}
	readers := s.projectReaders()
	select {
	case readers.busy <- struct{}{}:
	default:
		httptransport.WriteRefusal(w, http.StatusTooManyRequests, "worktree_lifecycle_busy", "Worktree lifecycle work is already queued on this machine; try again shortly.")
		return
	}
	snap, err := readers.lifecycle.Remove(projectID, worktreeID)
	<-readers.busy
	var refusal *projects.Refusal
	if errors.As(err, &refusal) {
		httptransport.WriteRefusal(w, refusal.Status, refusal.Code, refusal.Message)
		return
	}
	if err != nil {
		httptransport.WriteRawRefusal(w, http.StatusInternalServerError, "worktree_remove_failed", err.Error())
		return
	}
	httptransport.WriteJSON(w, struct {
		Snapshot *projects.Snapshot `json:"projectWorktreeLifecycle"`
	}{snap})
}
