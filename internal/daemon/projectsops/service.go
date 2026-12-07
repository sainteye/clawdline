// Package projectsops serves Project and operations HTTP features.
package projectsops

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/githubissues"
	"github.com/sainteye/clawdline/internal/adapters/memory"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/projectsync"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Options supplies the module's machine-scoped dependencies.
type Options struct {
	StateDir    string
	Icons       *icon.Registry
	Jira        daemonports.JiraPort
	CodeGraph   func(enabled func() bool) CodeGraphPort
	OpsDocs     func(token func(context.Context) string) OpsDocsPort
	Links       ProjectLinksPort
	ProjectSync ProjectSyncFactory
}

// Service owns the extracted Project and operations routes.
type Service struct {
	stateDir string
	runtime  daemonports.ProjectsOpsRuntime
	jira     daemonports.JiraPort

	icons       *icon.Registry
	readersOnce sync.Once
	readers     *projectReaders
	projectKeys projectKeyCache
	gitNotRepos func() *git.NotRepos

	codegraphMu      sync.Mutex
	codegraphFactory func(enabled func() bool) CodeGraphPort
	codegraphPort    CodeGraphPort

	githubMu   sync.Mutex
	githubConn *githubissues.Connection
	issueSync  *issueSyncWorker

	opsMu          sync.Mutex
	opsDocSvc      *app.OpsDocuments
	opsDocsFactory func(token func(context.Context) string) OpsDocsPort
	opsDocsPort    OpsDocsPort

	links ProjectLinksPort

	memory             *memory.Store
	projectSync        ProjectSyncPort
	projectSyncFactory ProjectSyncFactory
	projectMirror      *projectsync.Mirror
}

// New constructs a standalone module.
func New(opts Options) (*Service, error) {
	mirror, err := openProjectMirror(opts)
	if err != nil {
		return nil, err
	}
	icons := opts.Icons
	if icons == nil {
		icons, err = icon.NewRegistryWithOverrides(opts.StateDir)
		if err != nil {
			return nil, fmt.Errorf("could not open project icons: %w", err)
		}
	}
	s := &Service{
		icons:              icons,
		gitNotRepos:        sync.OnceValue(newGitNotRepos),
		stateDir:           opts.StateDir,
		jira:               opts.Jira,
		codegraphFactory:   opts.CodeGraph,
		opsDocsFactory:     opts.OpsDocs,
		links:              opts.Links,
		memory:             memory.SharedStore(opts.StateDir),
		projectSyncFactory: opts.ProjectSync,
		projectMirror:      mirror,
	}
	if s.links != nil {
		s.links.SetLimit(httptransport.CapacityLimit(capacity.CacheSessionLinks))
	}
	return s, nil
}

// BindRuntime supplies the shared daemon dependencies before serving.
func (s *Service) BindRuntime(runtime daemonports.ProjectsOpsRuntime) {
	s.runtime = runtime
	s.bindProjectSync()
}

// Icons returns the registry shared with Session and Bot metadata.
func (s *Service) Icons() *icon.Registry { return s.icons }

// ProjectMemoryStore returns the store shared by HTTP routes and Session launches.
func (s *Service) ProjectMemoryStore() *memory.Store { return s.memory }

var _ httptransport.RouteModule = (*Service)(nil)
var _ daemonports.ProjectsOpsService = (*Service)(nil)

// StaticRoutes declares the module's endpoints for contract generation.
func StaticRoutes() []httptransport.Route {
	var service *Service
	specs := service.Routes()
	routes := make([]httptransport.Route, 0, len(specs))
	for _, spec := range specs {
		routes = append(routes, spec.Route)
	}
	return routes
}

// Routes registers the module's independent routes with their gate policies.
func (s *Service) Routes() []httptransport.RouteSpec {
	trackerPolicy := httptransport.PolicyLocalOrSend("This device may read, and not change the issue tracker connections.")
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/places"}, Handle: s.placesRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/places/"}, Handle: s.placeRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-folders"}, Handle: s.projectFoldersRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/projects"}, Handle: s.projectCatalogRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/projects/"}, Handle: s.projectsRoute, Policy: httptransport.PolicyProjects},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/integrations/jira"}, Handle: s.jiraIntegrationRoute, Policy: trackerPolicy},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/integrations/jira/projects"}, Handle: s.jiraProjectsRoute, Policy: httptransport.PolicyDeviceDefault},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/orchestrator/codegraph/query"}, Handle: s.codegraphQueryRoute, Policy: httptransport.PolicyOrchestrator},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/integrations/github"}, Handle: s.githubIntegrationRoute, Policy: trackerPolicy},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/integrations/github/device"}, Handle: s.githubDeviceRoute, Policy: trackerPolicy},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/issue-sync/"}, Handle: s.issueSyncRoute, Policy: trackerPolicy},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/devstacks"}, Handle: s.devStacksRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/ops"}, Handle: s.opsAgentRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/ops/"}, Handle: s.opsAgentRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/project-sync/"}, Handle: s.projectSyncRoute, Policy: httptransport.PolicyDeviceDefault},
	}
}

func (s *Service) handleProjectSubroute(w http.ResponseWriter, r *http.Request, parts []string) bool {
	if len(parts) < 2 || parts[0] == "" {
		return false
	}
	switch {
	case parts[1] == "ops" && len(parts) <= 4:
		s.opsRoute(w, r, parts[0], parts[2:])
	case parts[1] == "codegraph" && len(parts) == 2:
		s.projectCodeGraphRoute(w, r, parts[0])
	case parts[1] == "devstack" && len(parts) == 2:
		s.projectDevStackRoute(w, r, parts[0])
	case parts[1] == "unify" && len(parts) == 2:
		s.projectUnifyRoute(w, r, parts[0])
	case parts[1] == "memory" && len(parts) == 2:
		s.projectMemoryRoute(w, r, parts[0], "")
	case parts[1] == "memory" && len(parts) == 3 && parts[2] != "":
		s.projectMemoryRoute(w, r, parts[0], parts[2])
	case parts[1] == "memory-groups" && len(parts) == 3 && parts[2] != "":
		s.projectMemoryGroupRoute(w, r, parts[0], parts[2])
	case (parts[1] == "memory-dream" || parts[1] == "memory-search") && len(parts) == 2:
		s.projectMemoryDreamRoute(w, r, parts[0], "", parts[1])
	case parts[1] == "memory" && len(parts) == 4 && parts[2] != "" && (parts[3] == "restore" || parts[3] == "review"):
		s.projectMemoryDreamRoute(w, r, parts[0], parts[2], parts[3])
	default:
		return false
	}
	return true
}

// HandleSessionRoute handles the module's subresources after Session admission.
func (s *Service) HandleSessionRoute(w http.ResponseWriter, r *http.Request) bool {
	rest, ok := strings.CutPrefix(httptransport.RoutePath(r), "/v1/sessions/")
	encodedID, name, found := strings.Cut(rest, "/")
	if !ok || !found || encodedID == "" {
		return false
	}
	switch {
	case name == "codegraph":
		s.sessionCodeGraphRoute(w, r, httptransport.DecodeSegment(encodedID))
	case name == "git/diff" && r.Method == http.MethodGet:
		s.sessionGitDiffRoute(w, r, httptransport.DecodeSegment(encodedID))
	case name == "git" && r.Method == http.MethodGet:
		s.sessionGitRoute(w, r, httptransport.DecodeSegment(encodedID))
	case name == "links" && r.Method == http.MethodGet:
		s.sessionLinksRoute(w, r, httptransport.DecodeSegment(encodedID))
	default:
		return false
	}
	return true
}

// CodeGraphPort owns local CodeGraph indexing, status views, and queries.
type CodeGraphPort interface {
	BuildBodyBytesLimit() int64
	QueryBodyBytesLimit() int64
	QueryBytesLimit() int
	Start(root, key string) (any, error)
	View(ctx context.Context, root string) (any, error)
	Query(ctx context.Context, dir, query string) (any, error)
	ServiceCount() int64
	Counts() (active, held int64)
	Close(ctx context.Context) error
	ErrorCode(err error) (string, bool)
}

// OpsDocsPort inspects and probes a Project's Ops repository setup.
type OpsDocsPort interface {
	Setup(ctx context.Context, key string) contract.OpsSetup
	Probe(ctx context.Context, key string, setup *contract.OpsSetup)
	SetExcluded(ctx context.Context, key string, exclude bool) error
	IsNoRepository(err error) bool
	Cached() int
}
