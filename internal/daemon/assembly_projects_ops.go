package daemon

import (
	"context"
	"log"
	"net/http"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/memory"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

// ProjectsOpsRuntime binds the shared dependencies after the Server is constructed.
func (part *productAssembly) ProjectsOpsRuntime() daemonports.ProjectsOpsRuntime {
	s := part.server
	return daemonports.ProjectsOpsRuntime{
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

func (part *productAssembly) listProjectPlaces(live []string, limit int) []projects.Place {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.ListProjectPlaces(live, limit)
	}
	return nil
}

func (part *productAssembly) registeredPlaceForStart(id string) (projects.Place, bool) {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.RegisteredPlaceForStart(id)
	}
	return projects.Place{}, false
}

func (part *productAssembly) liveProjectSessions(ctx context.Context) session.Inventory {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.LiveProjectSessions(ctx)
	}
	return session.Inventory{}
}

func (part *productAssembly) liveDirectories(ctx context.Context) []string {
	s := part.server
	var directories []string
	for _, row := range s.liveProjectSessions(ctx).Sessions {
		directories = append(directories, row.CWD)
	}
	return directories
}

func (part *productAssembly) availableAssistants() []contract.StartAssistant {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.AvailableAssistants()
	}
	return nil
}

func (part *productAssembly) cachedProjectKey(cwd string) (string, bool) {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.SessionProjectKey(cwd)
	}
	return "", false
}

func (part *productAssembly) sessionDevStackSetup(cwd string) contract.ProjectServerSetup {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.SessionDevStackSetup(cwd)
	}
	return contract.ProjectServerSetupMissing
}

func (part *productAssembly) memoryStore() *memory.Store {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.ProjectMemoryStore()
	}
	return memory.SharedStore(s.cfg.Dir)
}

func (part *productAssembly) memoryLaunchText(dir string) string {
	s := part.server
	text, err := s.memoryStore().LaunchText(dir)
	if err != nil {
		log.Printf("memory: the shared memory of %s could not be read; the session starts without it: %v", dir, err)
		return ""
	}
	return text
}

func (part *productAssembly) projectsOps() daemonports.ProjectsOpsService {
	s := part.server
	if s.ext == nil {
		return nil
	}
	return s.ext.projectsOps
}

func (part *productAssembly) configureCodegraphGuidance(ctx context.Context, w http.ResponseWriter, r *http.Request, id string, raw []byte) {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		svc.ConfigureCodegraphGuidance(ctx, w, r, id, raw)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}

func (part *productAssembly) fillCodegraphGuidance(ctx context.Context, item session.Session, info *contract.SessionInfo) {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		svc.FillCodegraphGuidance(ctx, item, info)
	}
}

func (part *productAssembly) prepareCodegraphSend(ctx context.Context, id, expected, text string) (string, func(error), error) {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.PrepareCodegraphSend(ctx, id, expected, text)
	}
	return "", func(error) {}, nil
}

// StopCodeGraph stops the machine's local index workers.
func (part *productAssembly) StopCodeGraph(ctx context.Context) error {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.StopCodeGraph(ctx)
	}
	return nil
}

// StopGitHub ends any GitHub device flow still waiting for the person.
func (part *productAssembly) StopGitHub() {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		svc.StopGitHub()
	}
}

// StartIssueSync runs the Project issue reconciler until ctx ends.
func (part *productAssembly) StartIssueSync(ctx context.Context) func() {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.StartIssueSync(ctx)
	}
	return func() {}
}

// SettleOpsRenames finishes or undoes renames a stopped daemon left.
func (part *productAssembly) SettleOpsRenames(ctx context.Context) error {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.SettleOpsRenames(ctx)
	}
	return nil
}

func (part *productAssembly) issueSyncTarget(w http.ResponseWriter, r *http.Request, path string, req *workv2.IssueSyncRequest) (*work.IssueTarget, bool) {
	s := part.server
	if req == nil {
		return nil, true
	}
	if svc := s.projectsOps(); svc != nil {
		return svc.IssueSyncTarget(w, r, path, req)
	}
	httptransport.WriteNoSuchRoute(w, r)
	return nil, false
}

func (part *productAssembly) wakeIssueSync() {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		svc.WakeIssueSync()
	}
}

func (part *productAssembly) fillSessionLinks(ctx context.Context, cwd string, info *contract.SessionInfo) {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		svc.FillSessionLinks(ctx, cwd, info)
		return
	}
	info.Links = []contract.ProjectLink{}
	info.Deploy = []contract.ProjectLink{}
	info.LinksObservedAt = float64(time.Now().UnixMilli()) / 1000
}

func (part *productAssembly) linksReading() capacity.Reading {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.LinksReading()
	}
	return capacity.Reading{Known: true, Note: "nothing has asked where a project can be opened"}
}

// projectCatalogFrom builds the Project catalog from an already-read session
// inventory so a Board page scans terminals once instead of twice.
func (part *productAssembly) projectCatalogFrom(inv session.Inventory) map[string]workv2.ProjectWire {
	s := part.server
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
			Icon: daemonports.WireIcon(mark), Available: true}
	}
	return out
}

func (part *productAssembly) workV2Project(ctx context.Context, id string) (workv2.ProjectWire, bool) {
	s := part.server
	p, ok := s.workV2Projects(ctx)[id]
	if ok && !projects.MayInspectInBackground(p.Path) {
		// This route names one selected Project. Resolve it now, while the
		// catalog above remains safe to build for every saved Project.
		p.Path, ok = projects.CanonicalProjectKey(p.Path)
	}
	return p, ok
}

func (part *productAssembly) workV2Projects(ctx context.Context) map[string]workv2.ProjectWire {
	s := part.server
	return s.projectCatalogFrom(s.liveProjectSessions(ctx))
}
