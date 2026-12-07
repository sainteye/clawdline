package projectsops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/domain/icon"
	domain "github.com/sainteye/clawdline/internal/domain/projectsync"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// CloneRootEnv overrides where a mirror clones a repository it does not have.
const CloneRootEnv = "CLAWDLINE_PROJECTS_ROOT"

// syncPlaces is how many places a manifest is built from. The start sheet
// shows forty; a manifest is every project this machine knows.
const syncPlaces = 256

// Typed refusals mapped by ProjectSyncPort implementations.
var (
	ErrProjectSyncSourceMismatch = errors.New("this project already mirrors another machine")
	ErrProjectSyncCloneTarget    = errors.New("the clone destination already exists and is not this repository")
	ErrProjectSyncCloneBusy      = errors.New("this machine is already cloning as many repositories as it will at once")
	ErrProjectSyncNotOffered     = errors.New("this machine does not offer that repository")
	ErrProjectSyncInvalid        = errors.New("the project settings are not valid")
	ErrProjectSyncNoCloneRoot    = errors.New("this machine has no place to clone into")
)

// ProjectSyncCheckout is one canonical project root offered by this machine.
type ProjectSyncCheckout struct {
	Path  string
	Label string
}

// ProjectSyncApplyRequest is the decoded wire request for POST /v1/project-sync/mirror.
type ProjectSyncApplyRequest struct {
	Source        domain.Source `json:"source"`
	Project       domain.Entry  `json:"project"`
	Clone         bool          `json:"clone"`
	ReplaceSource bool          `json:"replace_source"`
}

// ProjectSyncDeps supplies daemon-owned callbacks when constructing a ProjectSyncPort.
type ProjectSyncDeps struct {
	Mirror    *domain.Mirror
	Checkouts func(ctx context.Context) []ProjectSyncCheckout
	Icon      func(path string) icon.Grid
	CloneRoot func() string
	Register  func(path string) error
}

// ProjectSyncPort supplies project settings, mirror actions, and capacity readings.
type ProjectSyncPort interface {
	Manifest(ctx context.Context) domain.Manifest
	Entry(ctx context.Context, repo string) (domain.Entry, error)
	State() any
	Detach(repo string) (bool, error)
	Apply(ctx context.Context, req ProjectSyncApplyRequest) (any, error)
	MirrorCount() (int64, bool)
	CloneCount() int64
}

// ProjectSyncFactory constructs a ProjectSyncPort bound to shared project data.
type ProjectSyncFactory func(ProjectSyncDeps) ProjectSyncPort

func openProjectMirror(opts Options) (*domain.Mirror, error) {
	if opts.ProjectSync == nil {
		return nil, nil
	}
	mirror, err := domain.OpenMirror(opts.StateDir)
	if err != nil {
		return nil, fmt.Errorf("could not open the project mirror: %w", err)
	}
	return mirror, nil
}

func (s *Service) bindProjectSync() {
	if s.projectSyncFactory == nil {
		return
	}
	s.icons.SetMirror(mirrorLookup(s.projectMirror))
	s.projectSync = s.projectSyncFactory(ProjectSyncDeps{
		Mirror:    s.projectMirror,
		Checkouts: s.syncCheckouts,
		Icon:      s.icons.For,
		CloneRoot: s.cloneRoot,
		Register: func(path string) error {
			_, err := s.ProjectRegistry().Add([]string{path}, time.Now())
			return err
		},
	})
}

// syncCheckouts are this machine's project roots: every place, folded onto
// the repository it belongs to, so a worktree is not a second project.
func (s *Service) syncCheckouts(ctx context.Context) []ProjectSyncCheckout {
	paths := s.ListProjectPlaces(s.liveDirectories(ctx), syncPlaces)
	seen := map[string]bool{}
	var out []ProjectSyncCheckout
	for _, place := range paths {
		root, ok := projects.CanonicalProjectKey(place.Path)
		if !ok || seen[root] {
			continue
		}
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			continue
		}
		seen[root] = true
		label := s.icons.Label(root)
		if label == "" {
			label = filepath.Base(root)
		}
		out = append(out, ProjectSyncCheckout{Path: root, Label: label})
	}
	return out
}

// cloneRoot is where a repository this machine lacks is cloned: the
// environment's choice, else the directory most of this machine's projects
// already sit in, else ~/projects.
func (s *Service) cloneRoot() string {
	if dir := os.Getenv(CloneRootEnv); dir != "" && filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	counts := map[string]int{}
	for _, c := range s.syncCheckouts(context.Background()) {
		counts[filepath.Dir(c.Path)]++
	}
	best, most := "", 0
	parents := make([]string, 0, len(counts))
	for p := range counts {
		parents = append(parents, p)
	}
	sort.Strings(parents)
	for _, p := range parents {
		if counts[p] > most {
			best, most = p, counts[p]
		}
	}
	if best != "" {
		return best
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "projects")
}

// projectSyncRoute is the source's offer and the mirror's own record:
//
//	GET    /v1/project-sync/manifest            what this machine offers
//	GET    /v1/project-sync/entry?repo=…        one offered project, with contents
//	GET    /v1/project-sync/mirror              what this machine mirrors
//	POST   /v1/project-sync/mirror              apply one project from a source
//	DELETE /v1/project-sync/mirror?repo=…       make a mirrored project local again
func (s *Service) projectSyncRoute(w http.ResponseWriter, r *http.Request) {
	if s.projectSync == nil {
		httptransport.WriteRefusal(w, 503, "project_sync_unavailable", "Project settings sync is not available on this machine.")
		return
	}
	switch strings.TrimPrefix(httptransport.RoutePath(r), "/v1/project-sync/") {
	case "manifest":
		if r.Method != http.MethodGet {
			httptransport.WriteRefusal(w, 405, "method_not_allowed", "GET only")
			return
		}
		if r.URL.RawQuery != "" {
			httptransport.WriteRefusal(w, 400, "bad_request", "The manifest takes no query fields.")
			return
		}
		httptransport.WriteJSON(w, s.projectSync.Manifest(r.Context()))
	case "entry":
		if r.Method != http.MethodGet {
			httptransport.WriteRefusal(w, 405, "method_not_allowed", "GET only")
			return
		}
		repo, ok := onlyRepo(w, r)
		if !ok {
			return
		}
		entry, err := s.projectSync.Entry(r.Context(), repo)
		if errors.Is(err, ErrProjectSyncNotOffered) {
			httptransport.WriteRawRefusal(w, 404, "project_not_offered", "This machine does not offer "+repo+".")
			return
		}
		if err != nil {
			httptransport.WriteRawRefusal(w, 503, "project_unreadable", err.Error())
			return
		}
		httptransport.WriteJSON(w, map[string]any{"project": entry})
	case "mirror":
		switch r.Method {
		case http.MethodGet:
			if r.URL.RawQuery != "" {
				httptransport.WriteRefusal(w, 400, "bad_request", "The mirror takes no query fields.")
				return
			}
			httptransport.WriteJSON(w, s.projectSync.State())
		case http.MethodPost:
			s.projectMirrorApply(w, r)
		case http.MethodDelete:
			if !httptransport.MaySend(r) {
				httptransport.WriteRefusal(w, 403, "forbidden", "This device may read, and not send.")
				return
			}
			repo, ok := onlyRepo(w, r)
			if !ok {
				return
			}
			removed, err := s.projectSync.Detach(repo)
			if err != nil {
				httptransport.WriteRefusal(w, 503, "mirror_store_unavailable", "The mirror could not be saved. Try again.")
				return
			}
			httptransport.WriteJSON(w, map[string]any{"ok": true, "repo": repo, "removed": removed})
		default:
			httptransport.WriteRefusal(w, 405, "method_not_allowed", "GET, POST or DELETE")
		}
	default:
		httptransport.WriteRefusal(w, 404, "not_found", "No such project sync route.")
	}
}

func onlyRepo(w http.ResponseWriter, r *http.Request) (string, bool) {
	q := r.URL.Query()
	repo := q.Get("repo")
	if len(q) != 1 || len(q["repo"]) != 1 || !domain.ValidRepo(repo) {
		httptransport.WriteRefusal(w, 400, "bad_request", "Name one repository as ?repo=host/owner/name.")
		return "", false
	}
	return repo, true
}

func (s *Service) projectMirrorApply(w http.ResponseWriter, r *http.Request) {
	if !httptransport.MaySend(r) {
		httptransport.WriteRefusal(w, 403, "forbidden", "This device may read, and not send.")
		return
	}
	if r.URL.RawQuery != "" {
		httptransport.WriteRefusal(w, 400, "bad_request", "An apply takes no query fields.")
		return
	}
	var req ProjectSyncApplyRequest
	r.Body = http.MaxBytesReader(w, r.Body, domain.MaxEntryBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httptransport.WriteRefusal(w, 413, "body_too_large", "One project's settings exceed 4 MiB.")
		} else {
			httptransport.WriteRefusal(w, 400, "invalid_project", "Supply a source, a project and whether to clone it.")
		}
		return
	}
	if dec.Decode(new(any)) != io.EOF {
		httptransport.WriteRefusal(w, 400, "invalid_project", "Supply one JSON object.")
		return
	}
	if len(req.Source.Machine) > 256 || len(req.Source.Name) > 200 {
		httptransport.WriteRefusal(w, 422, "invalid_project", "The source is named in at most 200 bytes.")
		return
	}
	result, err := s.projectSync.Apply(r.Context(), req)
	switch {
	case errors.Is(err, ErrProjectSyncSourceMismatch):
		httptransport.WriteRawRefusal(w, 409, "mirror_source_mismatch", err.Error())
	case errors.Is(err, ErrProjectSyncCloneTarget):
		httptransport.WriteRawRefusal(w, 409, "clone_target_exists", err.Error())
	case errors.Is(err, ErrProjectSyncCloneBusy):
		httptransport.WriteRefusal(w, 429, "clone_busy", err.Error())
	case errors.Is(err, domain.ErrMirrorCapacity):
		httptransport.WriteRefusal(w, 409, "mirror_capacity", err.Error())
	case errors.Is(err, ErrProjectSyncInvalid):
		httptransport.WriteRawRefusal(w, 422, "invalid_project", err.Error())
	case errors.Is(err, ErrProjectSyncNoCloneRoot):
		httptransport.WriteRefusal(w, 409, "clone_root_unavailable", err.Error())
	case err != nil:
		httptransport.WriteRawRefusal(w, 503, "mirror_store_unavailable", err.Error())
	default:
		httptransport.WriteJSON(w, map[string]any{"ok": true, "result": result})
	}
}

// mirrorLookup is the icon registry's view of the mirror.
func mirrorLookup(m *domain.Mirror) func(string) (icon.Grid, string, bool) {
	return func(cwd string) (icon.Grid, string, bool) {
		rec, ok := m.Lookup(cwd)
		if !ok {
			return icon.Grid{}, "", false
		}
		return rec.Icon, rec.Label, true
	}
}
