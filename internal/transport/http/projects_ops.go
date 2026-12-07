package http

import (
	"context"
	"log"
	"net/http"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/memory"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

// ProjectsOpsService connects shared Project and Session entry points to the
// extracted module. The module owns its adapters and all feature state.
type ProjectsOpsService interface {
	HandleSessionRoute(http.ResponseWriter, *http.Request) bool
	ConfigureCodegraphGuidance(context.Context, http.ResponseWriter, *http.Request, string, []byte)
	FillCodegraphGuidance(context.Context, session.Session, *contract.SessionInfo)
	PrepareCodegraphSend(context.Context, string, string, string) (string, func(error), error)
	StopCodeGraph(context.Context) error
	StopGitHub()
	StartIssueSync(context.Context) func()
	SettleOpsRenames(context.Context) error
	IssueSyncTarget(http.ResponseWriter, *http.Request, string, *workv2.IssueSyncRequest) (*work.IssueTarget, bool)
	WakeIssueSync()
	FillSessionLinks(context.Context, string, *contract.SessionInfo)
	LinksReading() capacity.Reading
	ProjectMemoryStore() *memory.Store
	Icons() *icon.Registry
	ProjectRegistry() *projects.PlaceRegistry
	ListProjectPlaces([]string, int) []projects.Place
	RegisteredPlaceForStart(string) (projects.Place, bool)
	LiveProjectSessions(context.Context) session.Inventory
	AvailableAssistants() []contract.StartAssistant
	SessionProjectKey(string) (string, bool)
	SessionDevStackSetup(string) contract.ProjectServerSetup
}

// ProjectsOpsRuntime supplies shared identity, catalog, and persistence operations.
type ProjectsOpsRuntime struct {
	Store                   *store.Store
	FindSession             func(context.Context, string) (session.Session, error)
	FindSessionForRead      func(context.Context, string) (session.Session, error)
	AdmitPinnedTarget       func(http.ResponseWriter, *http.Request, string) bool
	FillWorkflowInfo        func(context.Context, session.Session, *contract.SessionInfo)
	SessionTodoConversation func(context.Context, string, bool) (string, error)
	Project                 func(context.Context, string) (workv2.ProjectWire, bool)
	Projects                func(context.Context) map[string]workv2.ProjectWire
	ReadInventory           func(context.Context) session.Inventory
	VisitProjectActivity    func([]string, func(string, time.Time))
	ManagedWorktreeRoot     func() string
	TaskEvidence            func() projects.TaskEvidence
	TaskProjectDirs         func() []string
	OtherStartAssistants    func() []contract.StartAssistant
	PlaceRoute              http.HandlerFunc
	AntigravityConsent      func(http.ResponseWriter, *http.Request, string)
	ObserveQuota            func(string, time.Time) limits.Quota
}

// ProjectsOpsRuntime binds the shared dependencies after the Server is constructed.
func (s *Server) ProjectsOpsRuntime() ProjectsOpsRuntime {
	return ProjectsOpsRuntime{
		Store:                   s.store,
		FindSession:             s.FindSession,
		FindSessionForRead:      s.FindSessionForRead,
		AdmitPinnedTarget:       s.admitPinnedTarget,
		FillWorkflowInfo:        s.fillWorkflowInfo,
		SessionTodoConversation: s.sessionTodoConversation,
		Project:                 s.workV2Project,
		Projects:                func(ctx context.Context) map[string]workv2.ProjectWire { return s.workV2Projects(ctx) },
		ReadInventory:           s.reading,
		VisitProjectActivity: func(paths []string, visit func(string, time.Time)) {
			for _, host := range s.ownedHosts() {
				for path, at := range host.ProjectActivity(paths) {
					visit(path, at)
				}
			}
		},
		ManagedWorktreeRoot: func() string {
			if s.broker != nil {
				return s.broker.WorktreeRoot()
			}
			return ""
		},
		TaskEvidence:    s.lifecycleEvidence,
		TaskProjectDirs: s.taskProjectDirs,
		OtherStartAssistants: func() []contract.StartAssistant {
			if ag := s.antigravityService(); ag != nil {
				return ag.AvailableAssistants()
			}
			return nil
		},
		PlaceRoute:         s.placeRoute,
		AntigravityConsent: s.antigravityProjectConsentRoute,
		ObserveQuota: func(assistant string, now time.Time) limits.Quota {
			return s.quotaReader().Observe(assistant, now)
		},
	}
}

func (s *Server) listProjectPlaces(live []string, limit int) []projects.Place {
	if svc := s.projectsOps(); svc != nil {
		return svc.ListProjectPlaces(live, limit)
	}
	return nil
}

func (s *Server) registeredPlaceForStart(id string) (projects.Place, bool) {
	if svc := s.projectsOps(); svc != nil {
		return svc.RegisteredPlaceForStart(id)
	}
	return projects.Place{}, false
}

func (s *Server) liveProjectSessions(ctx context.Context) session.Inventory {
	if svc := s.projectsOps(); svc != nil {
		return svc.LiveProjectSessions(ctx)
	}
	return session.Inventory{}
}

func (s *Server) liveDirectories(ctx context.Context) []string {
	var directories []string
	for _, row := range s.liveProjectSessions(ctx).Sessions {
		directories = append(directories, row.CWD)
	}
	return directories
}

func (s *Server) availableAssistants() []contract.StartAssistant {
	if svc := s.projectsOps(); svc != nil {
		return svc.AvailableAssistants()
	}
	return nil
}

func (s *Server) cachedProjectKey(cwd string) (string, bool) {
	if svc := s.projectsOps(); svc != nil {
		return svc.SessionProjectKey(cwd)
	}
	return "", false
}

func (s *Server) sessionDevStackSetup(cwd string) contract.ProjectServerSetup {
	if svc := s.projectsOps(); svc != nil {
		return svc.SessionDevStackSetup(cwd)
	}
	return contract.ProjectServerSetupMissing
}

func (s *Server) memoryStore() *memory.Store {
	if svc := s.projectsOps(); svc != nil {
		return svc.ProjectMemoryStore()
	}
	return memory.SharedStore(s.cfg.Dir)
}

func (s *Server) memoryLaunchText(dir string) string {
	text, err := s.memoryStore().LaunchText(dir)
	if err != nil {
		log.Printf("memory: the shared memory of %s could not be read; the session starts without it: %v", dir, err)
		return ""
	}
	return text
}

func (s *Server) projectsOps() ProjectsOpsService {
	if s.ext == nil {
		return nil
	}
	return s.ext.projectsOps
}

func (s *Server) configureCodegraphGuidance(ctx context.Context, w http.ResponseWriter, r *http.Request, id string, raw []byte) {
	if svc := s.projectsOps(); svc != nil {
		svc.ConfigureCodegraphGuidance(ctx, w, r, id, raw)
		return
	}
	writeNoSuchRoute(w, r)
}

func (s *Server) fillCodegraphGuidance(ctx context.Context, item session.Session, info *contract.SessionInfo) {
	if svc := s.projectsOps(); svc != nil {
		svc.FillCodegraphGuidance(ctx, item, info)
	}
}

func (s *Server) prepareCodegraphSend(ctx context.Context, id, expected, text string) (string, func(error), error) {
	if svc := s.projectsOps(); svc != nil {
		return svc.PrepareCodegraphSend(ctx, id, expected, text)
	}
	return "", func(error) {}, nil
}

// StopCodeGraph stops the machine's local index workers.
func (s *Server) StopCodeGraph(ctx context.Context) error {
	if svc := s.projectsOps(); svc != nil {
		return svc.StopCodeGraph(ctx)
	}
	return nil
}

// StopGitHub ends any GitHub device flow still waiting for the person.
func (s *Server) StopGitHub() {
	if svc := s.projectsOps(); svc != nil {
		svc.StopGitHub()
	}
}

// StartIssueSync runs the Project issue reconciler until ctx ends.
func (s *Server) StartIssueSync(ctx context.Context) func() {
	if svc := s.projectsOps(); svc != nil {
		return svc.StartIssueSync(ctx)
	}
	return func() {}
}

// SettleOpsRenames finishes or undoes renames a stopped daemon left.
func (s *Server) SettleOpsRenames(ctx context.Context) error {
	if svc := s.projectsOps(); svc != nil {
		return svc.SettleOpsRenames(ctx)
	}
	return nil
}

func (s *Server) issueSyncTarget(w http.ResponseWriter, r *http.Request, path string, req *workv2.IssueSyncRequest) (*work.IssueTarget, bool) {
	if req == nil {
		return nil, true
	}
	if svc := s.projectsOps(); svc != nil {
		return svc.IssueSyncTarget(w, r, path, req)
	}
	writeNoSuchRoute(w, r)
	return nil, false
}

func (s *Server) wakeIssueSync() {
	if svc := s.projectsOps(); svc != nil {
		svc.WakeIssueSync()
	}
}

func (s *Server) fillSessionLinks(ctx context.Context, cwd string, info *contract.SessionInfo) {
	if svc := s.projectsOps(); svc != nil {
		svc.FillSessionLinks(ctx, cwd, info)
		return
	}
	info.Links = []contract.ProjectLink{}
	info.Deploy = []contract.ProjectLink{}
	info.LinksObservedAt = float64(time.Now().UnixMilli()) / 1000
}

func (s *Server) linksReading() capacity.Reading {
	if svc := s.projectsOps(); svc != nil {
		return svc.LinksReading()
	}
	return capacity.Reading{Known: true, Note: "nothing has asked where a project can be opened"}
}

// SessionInWorkProject is whether a Session works in an item's Project, the check
// a person's "existing Session" assignment and a Session's claim both make.
func SessionInWorkProject(sess session.Session, item work.ItemV2) bool {
	canonical, ok := projects.CanonicalProjectKey(sess.CWD)
	return ok && canonical == item.ProjectPath
}

// projectCatalogFrom builds the Project catalog from an already-read session
// inventory so a Board page scans terminals once instead of twice.
func (s *Server) projectCatalogFrom(inv session.Inventory) map[string]workv2.ProjectWire {
	cwds := make([]string, 0, len(inv.Sessions))
	for _, l := range inv.Sessions {
		cwds = append(cwds, l.CWD)
	}
	out := map[string]workv2.ProjectWire{}
	for _, p := range s.listProjectPlaces(cwds, 40) {
		canonical := filepath.Clean(p.Path)
		if p.ProjectKey != "" {
			canonical = p.ProjectKey
		}
		if projects.MayInspectInBackground(p.Path) {
			var ok bool
			canonical, ok = projects.CanonicalProjectKey(p.Path)
			if !ok {
				continue
			}
		}
		label := p.Label
		if label == "" {
			label = filepath.Base(canonical)
		}
		mark := icon.Generated(canonical)
		if icons := s.ProjectIcons(); icons != nil {
			mark = icons.For(canonical)
		}
		out[p.ID] = workv2.ProjectWire{ID: p.ID, Label: label, Path: canonical,
			Icon: wireIcon(mark), Available: true}
	}
	return out
}

func (s *Server) workV2Project(ctx context.Context, id string) (workv2.ProjectWire, bool) {
	p, ok := s.workV2Projects(ctx)[id]
	if ok && !projects.MayInspectInBackground(p.Path) {
		// This route names one selected Project. Resolve it now, while the
		// catalog above remains safe to build for every saved Project.
		p.Path, ok = projects.CanonicalProjectKey(p.Path)
	}
	return p, ok
}

func (s *Server) workV2Projects(ctx context.Context) map[string]workv2.ProjectWire {
	return s.projectCatalogFrom(s.liveProjectSessions(ctx))
}
