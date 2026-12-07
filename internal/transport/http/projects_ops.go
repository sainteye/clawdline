package http

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

// ProjectsOpsService connects shared Project and Session entry points to the
// extracted module. The module owns its adapters and all feature state.
type ProjectsOpsService interface {
	HandleProjectRoute(http.ResponseWriter, *http.Request, []string) bool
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
	ReadDeploySetup(string, string, string, float64) (contract.ProjectDeploySetup, contract.ProjectDeployActivity)
	LinksReading() capacity.Reading
	ProjectFilesCapacityMeasures() map[string]func() capacity.Reading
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
	LiveDirectories         func(context.Context) []string
	ProjectIcon             func(string) *contract.Icon
}

// ProjectsOpsRuntime binds the shared dependencies after the Server is constructed.
func (s *Server) ProjectsOpsRuntime() ProjectsOpsRuntime {
	var projectIcon func(string) *contract.Icon
	if s.icons != nil {
		projectIcon = func(path string) *contract.Icon { return wireIcon(s.icons.For(path)) }
	}
	return ProjectsOpsRuntime{
		Store:                   s.store,
		FindSession:             s.FindSession,
		FindSessionForRead:      s.FindSessionForRead,
		AdmitPinnedTarget:       s.admitPinnedTarget,
		FillWorkflowInfo:        s.fillWorkflowInfo,
		SessionTodoConversation: s.sessionTodoConversation,
		Project:                 s.workV2Project,
		Projects:                func(ctx context.Context) map[string]workv2.ProjectWire { return s.workV2Projects(ctx) },
		LiveDirectories:         s.liveDirectories,
		ProjectIcon:             projectIcon,
	}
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
