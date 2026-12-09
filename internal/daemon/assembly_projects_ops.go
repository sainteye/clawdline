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
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

type projectsAssembly struct {
	host         daemonHost
	ext          *featureBindings
	sessions     *sessionAssembly
	lifecycle    *sessionLifecycleAssembly
	work         *workAssembly
	orchestrator *orchestratorAssembly
	configCloud  *configCloudAssembly
	integrations *integrationsAssembly
}

func (a *projectsAssembly) runtime() daemonports.ProjectsOpsRuntime {
	return daemonports.ProjectsOpsRuntime{
		Store:              a.host.storeHandle(),
		FindSession:        a.sessions.find,
		FindSessionForRead: a.sessions.findForRead,
		AdmitPinnedTarget:  a.lifecycle.admitPinnedTarget,
		FillWorkflowInfo: func(ctx context.Context, item session.Session, info *contract.SessionInfo) {
			if a.ext != nil && a.ext.orchestrator.FillWorkflowInfo != nil {
				a.ext.orchestrator.FillWorkflowInfo(ctx, item, info)
				return
			}
			info.Workflow = &contract.SessionWorkflow{State: "legacy_unsnapshotted"}
		},
		SessionTodoConversation: func(ctx context.Context, terminal string, forRead bool) (string, error) {
			if a.ext != nil && a.ext.work.TodoConversation != nil {
				return a.ext.work.TodoConversation(ctx, terminal, forRead)
			}
			return "", &app.WorkError{Status: http.StatusConflict, Code: "session_unavailable",
				Message: "The Session is unavailable or has no conversation id."}
		},
		Project:       a.workV2Project,
		Projects:      a.workV2Projects,
		ReadInventory: a.host.sessionProviders().Reading,
		VisitProjectActivity: func(paths []string, visit func(string, time.Time)) {
			for _, host := range a.integrations.ownedHosts() {
				for path, at := range host.ProjectActivity(paths) {
					visit(path, at)
				}
			}
		},
		ManagedWorktreeRoot: func() string {
			if broker := a.host.brokerHandle(); broker != nil {
				return broker.WorktreeRoot()
			}
			return ""
		},
		TaskEvidence: func() projects.TaskEvidence {
			if a.ext != nil && a.ext.orchestrator.LifecycleEvidence != nil {
				return a.ext.orchestrator.LifecycleEvidence()
			}
			return projects.TaskEvidence{}
		},
		TaskProjectDirs: func() []string {
			if a.ext != nil && a.ext.orchestrator.TaskProjectDirs != nil {
				return a.ext.orchestrator.TaskProjectDirs()
			}
			return nil
		},
		OtherStartAssistants: func() []contract.StartAssistant {
			if a.ext != nil && a.ext.antigravity != nil {
				return a.ext.antigravity.AvailableAssistants()
			}
			return nil
		},
		PlaceRoute:         a.sessions.placeRoute,
		AntigravityConsent: a.integrations.projectConsentRoute,
		ObserveQuota: func(assistant string, now time.Time) limits.Quota {
			return a.integrations.quotaReader().Observe(assistant, now)
		},
	}
}

func (a *projectsAssembly) listProjectPlaces(live []string, limit int) []projects.Place {
	if a.ext != nil && a.ext.projectsOps != nil {
		return a.ext.projectsOps.ListProjectPlaces(live, limit)
	}
	return nil
}

func (a *projectsAssembly) registeredPlaceForStart(id string) (projects.Place, bool) {
	if a.ext != nil && a.ext.projectsOps != nil {
		return a.ext.projectsOps.RegisteredPlaceForStart(id)
	}
	return projects.Place{}, false
}

func (a *projectsAssembly) liveProjectSessions(ctx context.Context) session.Inventory {
	if a.ext != nil && a.ext.projectsOps != nil {
		return a.ext.projectsOps.LiveProjectSessions(ctx)
	}
	return session.Inventory{}
}

func (a *projectsAssembly) liveDirectories(ctx context.Context) []string {
	var directories []string
	for _, row := range a.liveProjectSessions(ctx).Sessions {
		directories = append(directories, row.CWD)
	}
	return directories
}

func (a *projectsAssembly) availableAssistants() []contract.StartAssistant {
	if a.ext != nil && a.ext.projectsOps != nil {
		return a.ext.projectsOps.AvailableAssistants()
	}
	return nil
}

func (a *projectsAssembly) cachedProjectKey(cwd string) (string, bool) {
	if a.ext != nil && a.ext.projectsOps != nil {
		return a.ext.projectsOps.SessionProjectKey(cwd)
	}
	return "", false
}

func (a *projectsAssembly) memoryStore() *memory.Store {
	if a.ext != nil && a.ext.projectsOps != nil {
		return a.ext.projectsOps.ProjectMemoryStore()
	}
	return memory.SharedStore(a.host.config().Dir)
}

func (a *projectsAssembly) memoryLaunchText(dir string) string {
	text, err := a.memoryStore().LaunchText(dir)
	if err != nil {
		log.Printf("memory: the shared memory of %s could not be read; the session starts without it: %v", dir, err)
		return ""
	}
	return text
}

func (a *projectsAssembly) icons() *icon.Registry {
	if a.ext != nil && a.ext.projectsOps != nil {
		return a.ext.projectsOps.Icons()
	}
	return nil
}

func (a *projectsAssembly) registry() *projects.PlaceRegistry {
	if a.ext != nil && a.ext.projectsOps != nil {
		return a.ext.projectsOps.ProjectRegistry()
	}
	return nil
}

func (a *projectsAssembly) paths(limit int) []string {
	places := a.listProjectPlaces(nil, limit)
	out := make([]string, 0, len(places))
	for _, place := range places {
		out = append(out, place.Path)
	}
	return out
}

func (a *projectsAssembly) recentPlaces(ctx context.Context) []projects.Place {
	return a.listProjectPlaces(a.liveDirectories(ctx), 40)
}

// StartIssueSync runs the Project issue reconciler until ctx ends.
func (s *Server) StartIssueSync(ctx context.Context) func() {
	if s.ext != nil && s.ext.projectsOps != nil {
		return s.ext.projectsOps.StartIssueSync(ctx)
	}
	return func() {}
}

// SettleOpsRenames finishes or undoes renames a stopped daemon left.
func (s *Server) SettleOpsRenames(ctx context.Context) error {
	if s.ext != nil && s.ext.projectsOps != nil {
		return s.ext.projectsOps.SettleOpsRenames(ctx)
	}
	return nil
}

// projectCatalogFrom builds the Project catalog from an already-read session
// inventory so a Board page scans terminals once instead of twice.
func (a *projectsAssembly) projectCatalogFrom(inv session.Inventory) map[string]workv2.ProjectWire {
	cwds := make([]string, 0, len(inv.Sessions))
	for _, l := range inv.Sessions {
		cwds = append(cwds, l.CWD)
	}
	out := map[string]workv2.ProjectWire{}
	for _, p := range a.listProjectPlaces(cwds, 40) {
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
		if icons := a.icons(); icons != nil {
			mark = icons.For(canonical)
		}
		out[p.ID] = workv2.ProjectWire{ID: p.ID, Label: label, Path: canonical,
			Icon: daemonports.WireIcon(mark), Available: true}
	}
	return out
}

func (a *projectsAssembly) workV2Project(ctx context.Context, id string) (workv2.ProjectWire, bool) {
	p, ok := a.workV2Projects(ctx)[id]
	if ok && !projects.MayInspectInBackground(p.Path) {
		// This route names one selected Project. Resolve it now, while the
		// catalog above remains safe to build for every saved Project.
		p.Path, ok = projects.CanonicalProjectKey(p.Path)
	}
	return p, ok
}

func (a *projectsAssembly) workV2Projects(ctx context.Context) map[string]workv2.ProjectWire {
	return a.projectCatalogFrom(a.liveProjectSessions(ctx))
}
