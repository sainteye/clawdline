package daemonports

import (
	"context"
	"net/http"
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

// SessionInWorkProject is whether a Session works in an item's Project, the check
// a person's "existing Session" assignment and a Session's claim both make.
func SessionInWorkProject(sess session.Session, item work.ItemV2) bool {
	canonical, ok := projects.CanonicalProjectKey(sess.CWD)
	return ok && canonical == item.ProjectPath
}
