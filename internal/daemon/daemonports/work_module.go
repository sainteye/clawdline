package daemonports

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/repository"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	"github.com/sainteye/clawdline/internal/domain/work"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

// WorkBroker is the live Session and task behavior used by the work HTTP module.
type WorkBroker interface {
	RootAssignmentByID(context.Context, string) (orchestrator.RootAssignment, error)
	SessionTodos(context.Context, string, orchestrator.TodoFilter, string) (orchestrator.TodoPage, error)
	Record(context.Context, string) (orchestrator.Record, string, error)
	Authenticate(context.Context, string, string) (orchestrator.Record, string, error)
	NoticeSeen(context.Context, string, string)
	BindWork(context.Context, string, string, string) error
	LiveCaller(context.Context, string) (session.Session, error)
	WhoAmI(context.Context, string) (orchestrator.Identity, error)
	RunEffects(context.Context, []int64)
	ClearBotChildClose(ctx context.Context, id string, reportAt time.Time) error
	ClearBotRootClose(ctx context.Context, id, reportID string) error
	DetectLandingsFor(ctx context.Context, ids []string) []orchestrator.LandingDetection
	DisplayLanguage() string
	LiveBotChildren(ctx context.Context) ([]orchestrator.Record, error)
	LiveRootCaller(ctx context.Context, conversationID string) (session.Session, error)
	LiveRootSession(ctx context.Context, conversationID string) (session.Session, error)
	OpenRootAssignment(ctx context.Context, key string, req orchestrator.RootAssignmentRequest) (orchestrator.RootAssignment, bool, error)
	ProveWorkAutoCloseChild(ctx context.Context, r orchestrator.Record) string
	ProveWorkAutoCloseRoot(ctx context.Context, a orchestrator.RootAssignment, row session.Session, commit, checkout, evidence string) string
	RecordRootReminder(ctx context.Context, d orchestrator.RootReminder) error
	RecordWorkCloseBlocked(ctx context.Context, terminal, conversation, reportID, code string, link pa.WorkLink) error
	RecordWorkerReminder(ctx context.Context, d orchestrator.WorkerReminder) error
	Records(ctx context.Context) ([]orchestrator.Record, []orchestrator.Unreadable, error)
	ResultPath(taskID string) string
	RootAssignments(ctx context.Context) ([]orchestrator.RootAssignment, error)
	RootAssignmentsForTerminals(ctx context.Context, terminals []string) ([]orchestrator.RootAssignment, error)
	RootCompletions(ctx context.Context, conversation string) ([]orchestrator.Completion, error)
	RootExecutorMatches(a orchestrator.RootAssignment, row session.Session) bool
	SettleIntegratedWorkReview(ctx context.Context, r orchestrator.Record) string
}

// WorkRuntime supplies the shared state and callbacks the extracted work routes use.
type WorkRuntime struct {
	Store               *store.Store
	Broker              WorkBroker
	Reading             func(context.Context) session.Inventory
	FindSession         func(context.Context, string) (session.Session, error)
	FindSessionForRead  func(context.Context, string) (session.Session, error)
	RelayRun            func(context.Context, string) (*work.Run, error)
	ProductLanguage     func() string
	PushEnabled         func() bool
	PushDecision        func(context.Context, string, string, string) (int, int, error)
	DecisionClosed      func(context.Context, app.DecisionClosure)
	WaitingWorkUnits    func() int
	CloudMachineID      func() string
	SecretPending       func(string, string) bool
	SubmitSecret        func(http.ResponseWriter, *http.Request, string, string, string)
	ClaimSecret         func(http.ResponseWriter, *http.Request, string)
	FreshReading        func(context.Context) session.Inventory
	LiveProjectSessions func(context.Context) session.Inventory
	ProjectCatalog      func(session.Inventory) map[string]workv2.ProjectWire
	FindProject         func(context.Context, string) (workv2.ProjectWire, bool)

	Thumbnails                *artifacts.ThumbnailCache
	AgentSessions             func(http.ResponseWriter, *http.Request, []string)
	Actions                   func() app.Actions
	Coordinator               func() *app.Coordinator
	RequireSquadWorkActor     func(http.ResponseWriter, *http.Request, string) bool
	ResolveSquadLaunch        func(context.Context, string, string) (squad.LaunchSnapshot, error)
	DecisionAuthority         func(context.Context, string, string, time.Duration) (pa.DecisionAuthority, error)
	SessionDisplayLabel       func(context.Context, session.Session) string
	SessionTail               func(session.Session) (transcript.Page, error)
	IssueRun                  func(context.Context, *http.Request, session.Session, string)
	IssueSyncTarget           func(http.ResponseWriter, *http.Request, string, *workv2.IssueSyncRequest) (*work.IssueTarget, bool)
	WakeIssueSync             func()
	Receipted                 func(http.ResponseWriter, *http.Request, store.ReceiptKey, string, func(int) bool, func(http.ResponseWriter))
	RunIntent                 func(func()) bool
	SuggestPersona            func(context.Context, planner.PersonaRequest, string) (planner.PersonaSuggestion, error)
	ReplaceMachineItemReceipt func(context.Context, store.ReceiptKey, store.ReceiptAnswer) error
	WorkflowSettingsChanged   func(map[string]any, nextconfig.Values)
	Close                     WorkCloseRuntime
}

// WorkCloseGit reads repository evidence used for root reminders.
type WorkCloseGit interface {
	IsAncestor(ctx context.Context, repo, commit, branch string) (bool, error)
	Worktrees(ctx context.Context, repo string) ([]repository.WorktreeEntry, error)
	WorktreeCommitSince(ctx context.Context, dir string, since int64) (string, error)
}

// WorkCloseRuntime supplies the terminal, viewer, and release facts used by the automatic close sweep.
type WorkCloseRuntime struct {
	StateDir                   string
	ReminderLanguage           func() string
	ReviewSettled              func(context.Context, pa.WorkLink, bool) bool
	AuditClose                 func(context.Context, string, string) (WorkCloseAudit, string)
	CloseAudited               func(context.Context, string, session.Session) (session.Session, error)
	RecordAuditedRootClosure   func(context.Context, WorkCloseAudit, session.Session, string) error
	RecordCloseEvent           func(context.Context, string, string, map[string]any)
	RefreshWorkAutoCloseViewer func(context.Context, session.Session, time.Duration)
	ExternalViewerRefusal      func(context.Context, session.Session, time.Duration) string
	Git                        func() WorkCloseGit
	Version                    func() string
	RunningCommit              func() string
}

// WorkV2Hooks connects daemon dispatchers and read models to the work module.
type WorkV2Hooks struct {
	BoardTitles      func(context.Context, string, string, []string, []orchestrator.RootAssignment) (map[string]ownrecords.BoardTitle, error)
	OwnBoardTitles   func(context.Context, []ownrecords.Live, []orchestrator.RootAssignment) []ownrecords.BoardTitle
	SessionTodos     func(http.ResponseWriter, *http.Request, string)
	SessionTodosRead func(http.ResponseWriter, *http.Request, string)

	HeardFrom func(session.Session)

	ProposalDiagnostics func(context.Context) *contract.ProposalDiagnostics
	DecisionTrace       func(http.ResponseWriter, *http.Request) bool
	LogDecisionAnswer   func(string, string, string, string, string, bool, int64, string, error)

	WorkSystem func() *app.WorkSystemV2

	HasProject                   func(context.Context, string) bool
	TodoConversation             func(context.Context, string, bool) (string, error)
	RootReminderTail             func(session.Session) string
	AddUnacknowledgedCompletions func(context.Context, map[string]any, string)
	RunAutoClose                 func(context.Context, time.Duration)
	SettleAwaitedAssignments     func(context.Context)
	WorkViewerChanged            func()
	ViewSession                  func(string, time.Time)
	ViewerReading                func() capacity.Reading
	RefreshWorkViewer            func(context.Context, session.Session)
	WorkAutoCloseViewer          func(context.Context, session.Session) string
	RootCloseReport              func(context.Context, orchestrator.RootAssignment, session.Session, int64, bool) (WorkRootCloseReport, time.Time, string)
	ChildCloseProof              func(context.Context, orchestrator.Record, session.Session, store.Event) string
}

// TaskSecret reads the credential for a child task's request.
func TaskSecret(r *http.Request) string { return taskSecret(r) }

// ClaimOnce claims a write or returns its previously filed answer.
func ClaimOnce(st *store.Store, w http.ResponseWriter, r *http.Request, key store.ReceiptKey, digest string,
	policy store.ReceiptPolicy, mismatch string) (*store.ReceiptAnswer, bool) {
	return ClaimReceipt(st.Tasks.Receipts, w, r, key, digest, policy, mismatch)
}

// BeginWorkV2Write claims the work-system receipt or answers a replay.
func BeginWorkV2Write(st *store.Store, w http.ResponseWriter, r *http.Request, actor string, body []byte) (store.ReceiptKey, bool) {
	return beginWorkV2Write(st, w, r, actor, body)
}

// OptionalString encodes an empty wire string as null.
func OptionalString(v string) *string { return optionalString(v) }

// OptionalUnix encodes a zero wire time as null.
func OptionalUnix(t time.Time) *int64 { return optionalUnix(t) }

// DecisionWire is the decision contract shared with the Session to-do panel.
type DecisionWire struct {
	ID         string        `json:"id"`
	SessionID  string        `json:"session_id"`
	WorkID     *string       `json:"work_id"`
	TaskID     *string       `json:"task_id"`
	Project    *string       `json:"project"`
	Question   string        `json:"question"`
	Options    []work.Option `json:"options"`
	Default    string        `json:"default"`
	Blocking   bool          `json:"blocking"`
	State      string        `json:"state"`
	Answer     *string       `json:"answer"`
	AnsweredBy *string       `json:"answered_by"`
	AnsweredAt *int64        `json:"answered_at"`
	CreatedAt  int64         `json:"created_at"`
	DueAt      int64         `json:"due_at"`
	Push       string        `json:"push"`
	PushedAt   *int64        `json:"pushed_at"`
	Version    int64         `json:"version"`
}

// DecisionOf projects a decision into the shared wire contract.
func DecisionOf(d work.Decision) DecisionWire {
	return DecisionWire{ID: d.ID, SessionID: d.Session, WorkID: optionalString(d.WorkID), TaskID: optionalString(d.TaskID),
		Project: optionalString(d.Project), Question: d.Question, Options: d.Options, Default: d.Default,
		Blocking: d.Blocking, State: string(d.State), Answer: optionalString(d.Answer),
		AnsweredBy: optionalString(d.AnsweredBy), AnsweredAt: optionalUnix(d.AnsweredAt), CreatedAt: d.CreatedAt.Unix(),
		DueAt: d.DueAt.Unix(), Push: string(d.Push), PushedAt: optionalUnix(d.PushedAt), Version: d.Version}
}
