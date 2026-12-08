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
func ProjectsOpsRuntime(s *Server) daemonports.ProjectsOpsRuntime {
	return daemonports.ProjectsOpsRuntime{
		Store: s.store,
		FindSession: func(ctx context.Context, id string) (session.Session, error) {
			return FindSession(s, ctx, id)
		},
		FindSessionForRead: func(ctx context.Context, id string) (session.Session, error) {
			return FindSessionForRead(s, ctx, id)
		},
		AdmitPinnedTarget: func(w http.ResponseWriter, r *http.Request, id string) bool {
			return admitPinnedTarget(s, w, r, id)
		},
		FillWorkflowInfo: func(ctx context.Context, item session.Session, info *contract.SessionInfo) {
			fillWorkflowInfo(s, ctx, item, info)
		},
		SessionTodoConversation: func(ctx context.Context, terminal string, forRead bool) (string, error) {
			return sessionTodoConversation(s, ctx, terminal, forRead)
		},
		Project: func(ctx context.Context, id string) (workv2.ProjectWire, bool) {
			return workV2Project(s, ctx, id)
		},
		Projects:      func(ctx context.Context) map[string]workv2.ProjectWire { return workV2Projects(s, ctx) },
		ReadInventory: s.reading,
		VisitProjectActivity: func(paths []string, visit func(string, time.Time)) {
			for _, host := range ownedHosts(s) {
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
		TaskEvidence: func() projects.TaskEvidence {
			return lifecycleEvidence(s)
		},
		TaskProjectDirs: func() []string {
			return taskProjectDirs(s)
		},
		OtherStartAssistants: func() []contract.StartAssistant {
			if ag := antigravityService(s); ag != nil {
				return ag.AvailableAssistants()
			}
			return nil
		},
		PlaceRoute: func(w http.ResponseWriter, r *http.Request) {
			placeRoute(s, w, r)
		},
		AntigravityConsent: func(w http.ResponseWriter, r *http.Request, place string) {
			antigravityProjectConsentRoute(s, w, r, place)
		},
		ObserveQuota: func(assistant string, now time.Time) limits.Quota {
			return quotaReader(s).Observe(assistant, now)
		},
	}
}

func listProjectPlaces(s *Server, live []string, limit int) []projects.Place {
	if svc := projectsOps(s); svc != nil {
		return svc.ListProjectPlaces(live, limit)
	}
	return nil
}

func registeredPlaceForStart(s *Server, id string) (projects.Place, bool) {
	if svc := projectsOps(s); svc != nil {
		return svc.RegisteredPlaceForStart(id)
	}
	return projects.Place{}, false
}

func liveProjectSessions(s *Server, ctx context.Context) session.Inventory {
	if svc := projectsOps(s); svc != nil {
		return svc.LiveProjectSessions(ctx)
	}
	return session.Inventory{}
}

func liveDirectories(s *Server, ctx context.Context) []string {
	var directories []string
	for _, row := range liveProjectSessions(s, ctx).Sessions {
		directories = append(directories, row.CWD)
	}
	return directories
}

func availableAssistants(s *Server) []contract.StartAssistant {
	if svc := projectsOps(s); svc != nil {
		return svc.AvailableAssistants()
	}
	return nil
}

func cachedProjectKey(s *Server, cwd string) (string, bool) {
	if svc := projectsOps(s); svc != nil {
		return svc.SessionProjectKey(cwd)
	}
	return "", false
}

func sessionDevStackSetup(s *Server, cwd string) contract.ProjectServerSetup {
	if svc := projectsOps(s); svc != nil {
		return svc.SessionDevStackSetup(cwd)
	}
	return contract.ProjectServerSetupMissing
}

func memoryStore(s *Server) *memory.Store {
	if svc := projectsOps(s); svc != nil {
		return svc.ProjectMemoryStore()
	}
	return memory.SharedStore(s.cfg.Dir)
}

func memoryLaunchText(s *Server, dir string) string {
	text, err := memoryStore(s).LaunchText(dir)
	if err != nil {
		log.Printf("memory: the shared memory of %s could not be read; the session starts without it: %v", dir, err)
		return ""
	}
	return text
}

func projectsOps(s *Server) daemonports.ProjectsOpsService {
	if s.ext == nil {
		return nil
	}
	return s.ext.projectsOps
}

func configureCodegraphGuidance(s *Server, ctx context.Context, w http.ResponseWriter, r *http.Request, id string, raw []byte) {
	if svc := projectsOps(s); svc != nil {
		svc.ConfigureCodegraphGuidance(ctx, w, r, id, raw)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}

func fillCodegraphGuidance(s *Server, ctx context.Context, item session.Session, info *contract.SessionInfo) {
	if svc := projectsOps(s); svc != nil {
		svc.FillCodegraphGuidance(ctx, item, info)
	}
}

func prepareCodegraphSend(s *Server, ctx context.Context, id, expected, text string) (string, func(error), error) {
	if svc := projectsOps(s); svc != nil {
		return svc.PrepareCodegraphSend(ctx, id, expected, text)
	}
	return "", func(error) {}, nil
}

// StopCodeGraph stops the machine's local index workers.
func StopCodeGraph(s *Server, ctx context.Context) error {
	if svc := projectsOps(s); svc != nil {
		return svc.StopCodeGraph(ctx)
	}
	return nil
}

// StopGitHub ends any GitHub device flow still waiting for the person.
func StopGitHub(s *Server) {
	if svc := projectsOps(s); svc != nil {
		svc.StopGitHub()
	}
}

// StartIssueSync runs the Project issue reconciler until ctx ends.
func (s *Server) StartIssueSync(ctx context.Context) func() {
	if svc := projectsOps(s); svc != nil {
		return svc.StartIssueSync(ctx)
	}
	return func() {}
}

// SettleOpsRenames finishes or undoes renames a stopped daemon left.
func (s *Server) SettleOpsRenames(ctx context.Context) error {
	if svc := projectsOps(s); svc != nil {
		return svc.SettleOpsRenames(ctx)
	}
	return nil
}

func issueSyncTarget(s *Server, w http.ResponseWriter, r *http.Request, path string, req *workv2.IssueSyncRequest) (*work.IssueTarget, bool) {
	if req == nil {
		return nil, true
	}
	if svc := projectsOps(s); svc != nil {
		return svc.IssueSyncTarget(w, r, path, req)
	}
	httptransport.WriteNoSuchRoute(w, r)
	return nil, false
}

func wakeIssueSync(s *Server) {
	if svc := projectsOps(s); svc != nil {
		svc.WakeIssueSync()
	}
}

func fillSessionLinks(s *Server, ctx context.Context, cwd string, info *contract.SessionInfo) {
	if svc := projectsOps(s); svc != nil {
		svc.FillSessionLinks(ctx, cwd, info)
		return
	}
	info.Links = []contract.ProjectLink{}
	info.Deploy = []contract.ProjectLink{}
	info.LinksObservedAt = float64(time.Now().UnixMilli()) / 1000
}

func linksReading(s *Server) capacity.Reading {
	if svc := projectsOps(s); svc != nil {
		return svc.LinksReading()
	}
	return capacity.Reading{Known: true, Note: "nothing has asked where a project can be opened"}
}

// projectCatalogFrom builds the Project catalog from an already-read session
// inventory so a Board page scans terminals once instead of twice.
func projectCatalogFrom(s *Server, inv session.Inventory) map[string]workv2.ProjectWire {
	cwds := make([]string, 0, len(inv.Sessions))
	for _, l := range inv.Sessions {
		cwds = append(cwds, l.CWD)
	}
	out := map[string]workv2.ProjectWire{}
	for _, p := range listProjectPlaces(s, cwds, 40) {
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
		if icons := ProjectIcons(s); icons != nil {
			mark = icons.For(canonical)
		}
		out[p.ID] = workv2.ProjectWire{ID: p.ID, Label: label, Path: canonical,
			Icon: daemonports.WireIcon(mark), Available: true}
	}
	return out
}

func workV2Project(s *Server, ctx context.Context, id string) (workv2.ProjectWire, bool) {
	p, ok := workV2Projects(s, ctx)[id]
	if ok && !projects.MayInspectInBackground(p.Path) {
		// This route names one selected Project. Resolve it now, while the
		// catalog above remains safe to build for every saved Project.
		p.Path, ok = projects.CanonicalProjectKey(p.Path)
	}
	return p, ok
}

func workV2Projects(s *Server, ctx context.Context) map[string]workv2.ProjectWire {
	return projectCatalogFrom(s, liveProjectSessions(s, ctx))
}
