package http

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	gitadapter "github.com/sainteye/clawdline/internal/adapters/git"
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
	Git                        func() *gitadapter.Git
	Version                    func() string
	RunningCommit              func() string
}

// WorkV2Hooks connects transport-owned dispatchers and read models to the work module.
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

// WorkRuntime exposes the live dependencies used by the work module.
func (s *Server) WorkRuntime() WorkRuntime {
	rt := WorkRuntime{
		Store:              s.store,
		Reading:            s.Reading,
		FindSession:        s.FindSession,
		FindSessionForRead: s.FindSessionForRead,
		RelayRun:           s.relayRun,
		ProductLanguage:    s.productLanguage,
		PushEnabled:        func() bool { return s.notificationEnabled("push_on_board_decision") },
		PushDecision: func(ctx context.Context, title, body, tag string) (int, int, error) {
			d, err := s.PushSend(ctx, title, body, "", tag, "")
			return d.Sent, d.Failed, err
		},
		DecisionClosed: func(ctx context.Context, c app.DecisionClosure) {
			s.tellFormerOwner(ctx, c.Owner, c.Notice())
		},
		WaitingWorkUnits: s.workUnitsWaiting,
		CloudMachineID:   s.noteCloudMachineID,
		SecretPending: func(id, conversation string) bool {
			if pending := s.configOpsHooks().SecretPending; pending != nil {
				return pending(id, conversation)
			}
			return false
		},
		SubmitSecret: func(w http.ResponseWriter, r *http.Request, conversation, id, actor string) {
			if submit := s.configOpsHooks().SubmitSecretHandoff; submit != nil {
				submit(w, r, conversation, id, actor)
				return
			}
			writeNoSuchRoute(w, r)
		},
		ClaimSecret: func(w http.ResponseWriter, r *http.Request, conversation string) {
			if claim := s.configOpsHooks().ClaimSecretHandoff; claim != nil {
				claim(w, r, conversation)
				return
			}
			writeNoSuchRoute(w, r)
		},
		FreshReading:        s.freshReading,
		LiveProjectSessions: s.liveProjectSessions,
		ProjectCatalog:      s.projectCatalogFrom,
		FindProject:         s.workV2Project,

		AgentSessions:         s.agentSessions,
		Actions:               s.actions,
		Coordinator:           s.coordinator,
		RequireSquadWorkActor: s.requireSquadWorkActor,
		ResolveSquadLaunch:    s.ResolveSquadLaunch,
		DecisionAuthority:     s.workDecisionAuthority,

		SessionDisplayLabel: s.sessionDisplayLabel,
		SessionTail: func(item session.Session) (transcript.Page, error) {
			if tail := s.sessionFeaturesHooks().SessionTail; tail != nil {
				return tail(item)
			}
			return transcript.Page{}, transcript.ErrNoRecord
		},
		IssueRun:        s.issueRun,
		IssueSyncTarget: s.issueSyncTarget,
		WakeIssueSync:   s.wakeIssueSync,
		Receipted:       s.receipted,
		RunIntent:       s.sessionFeaturesHooks().RunIntent,

		Close: WorkCloseRuntime{
			StateDir:         s.cfg.Dir,
			ReminderLanguage: func() string { return AgentLanguage(s.cfg.Dir) },
			ReviewSettled:    s.workReviewSettled,
			AuditClose:       s.auditWorkClose,

			CloseAudited: s.closeAuditedWork,

			RecordAuditedRootClosure: s.recordAuditedRootClosure,

			RecordCloseEvent: s.recordCloseEvent,

			RefreshWorkAutoCloseViewer: s.refreshWorkAutoCloseViewer,

			ExternalViewerRefusal: s.externalWorkViewerRefusal,

			Git: func() *gitadapter.Git {
				if s.broker == nil {
					return nil
				}
				return s.broker.Git
			},

			Version: s.Version,

			RunningCommit: s.runningWorkCommit,
		},
	}
	if s.broker != nil {
		rt.Broker = s.broker
	}
	return rt
}

func (s *Server) noteCloudMachineID() string {
	line, _ := cloudLines.Load(s.cfg.Dir)
	if holder, ok := line.(CloudPairingLine); ok {
		if pairing := holder.Pairing(); pairing != nil {
			return pairing.MachineID
		}
	}
	return ""
}

func (s *Server) boardTitles(ctx context.Context, projectPath, assistant string, conversations []string,
	known []orchestrator.RootAssignment) (map[string]ownrecords.BoardTitle, error) {
	if hook := s.workHooks().BoardTitles; hook != nil {
		return hook(ctx, projectPath, assistant, conversations, known)
	}
	return nil, nil
}

func (s *Server) ownBoardTitles(ctx context.Context, lives []ownrecords.Live, known []orchestrator.RootAssignment) []ownrecords.BoardTitle {
	if hook := s.workHooks().OwnBoardTitles; hook != nil {
		return hook(ctx, lives, known)
	}
	return nil
}

func (s *Server) sessionTodos(w http.ResponseWriter, r *http.Request, id string) {
	if hook := s.workHooks().SessionTodos; hook != nil {
		hook(w, r, id)
		return
	}
	writeNoSuchRoute(w, r)
}

func (s *Server) sessionTodosRead(w http.ResponseWriter, r *http.Request, id string) {
	if hook := s.workHooks().SessionTodosRead; hook != nil {
		hook(w, r, id)
		return
	}
	writeNoSuchRoute(w, r)
}

func (s *Server) humanInterventions() *app.HumanInterventions {
	return app.NewHumanInterventions(s.store)
}

func (s *Server) heardFrom(sess session.Session) {
	if hook := s.workHooks().HeardFrom; hook != nil {
		hook(sess)
	}
}

func (s *Server) proposalDiagnostics(ctx context.Context) *contract.ProposalDiagnostics {
	if hook := s.workHooks().ProposalDiagnostics; hook != nil {
		return hook(ctx)
	}
	return nil
}

// TaskSecret reads the credential for a child task's request.
func TaskSecret(r *http.Request) string { return taskSecret(r) }

// ClaimOnce claims a write or returns its previously filed answer.
func ClaimOnce(st *store.Store, w http.ResponseWriter, r *http.Request, key store.ReceiptKey, digest string,
	policy store.ReceiptPolicy, mismatch string) (*store.ReceiptAnswer, bool) {
	return claimOnce(st, w, r, key, digest, policy, mismatch)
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

func (s *Server) workDecisionAuthority(ctx context.Context, conversation, offer string, age time.Duration) (pa.DecisionAuthority, error) {
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.DecisionAuthority(ctx, conversation, offer, age)
	}
	return pa.DecisionAuthority{}, errWorkBotUnavailable
}

func (s *Server) workReviewSettled(ctx context.Context, link pa.WorkLink, requested bool) bool {
	bots := s.projectAssistantRuntime()
	return bots != nil && bots.WorkReviewSettled(ctx, link, requested)
}

func (s *Server) auditWorkClose(ctx context.Context, actor, terminal string) (WorkCloseAudit, string) {
	audit, refusal := s.agentAuditClose(ctx, actor, terminal)
	if refusal != nil {
		return audit, refusal.code
	}
	return audit, ""
}

func (s *Server) closeAuditedWork(ctx context.Context, actor string, target session.Session) (session.Session, error) {
	return s.closeActionsAs(actor).CloseAudited(ctx, target)
}

func (s *Server) runningWorkCommit() string {
	if rel := s.ReleaseUpdater(); rel != nil {
		return rel.Status().Running.Stamp
	}
	return ""
}

func (s *Server) workV2() *app.WorkSystemV2 {
	if hook := s.workHooks().WorkSystem; hook != nil {
		return hook()
	}
	return app.NewWorkSystemV2(s.store)
}

func (s *Server) workViewerChanged() {
	if hook := s.workHooks().WorkViewerChanged; hook != nil {
		hook()
	}
}

func (s *Server) viewWorkSession(id string, at time.Time) {
	if hook := s.workHooks().ViewSession; hook != nil {
		hook(id, at)
	}
}

func (s *Server) workViewerReading() capacity.Reading {
	if hook := s.workHooks().ViewerReading; hook != nil {
		return hook()
	}
	return capacity.Reading{Known: true}
}

func (s *Server) workAutoCloseViewer(ctx context.Context, row session.Session) string {
	if hook := s.workHooks().WorkAutoCloseViewer; hook != nil {
		return hook(ctx, row)
	}
	return "terminal_viewer_unknown"
}

func (s *Server) rootCloseReport(ctx context.Context, a orchestrator.RootAssignment, row session.Session, run int64, legacy bool) (workRootCloseReport, time.Time, string) {
	if hook := s.workHooks().RootCloseReport; hook != nil {
		return hook(ctx, a, row, run, legacy)
	}
	return workRootCloseReport{}, time.Time{}, "work_report_unreadable"
}

func (s *Server) childCloseProof(ctx context.Context, r orchestrator.Record, row session.Session, run store.Event) string {
	if hook := s.workHooks().ChildCloseProof; hook != nil {
		return hook(ctx, r, row, run)
	}
	return "work_report_execution_unknown"
}

func (s *Server) addUnacknowledgedCompletions(ctx context.Context, answer map[string]any, conversation string) {
	if hook := s.workHooks().AddUnacknowledgedCompletions; hook != nil {
		hook(ctx, answer, conversation)
	}
}

func (s *Server) tellFormerOwner(ctx context.Context, previous work.AssignmentV2, notice string) {
	if previous.TerminalID == "" {
		return
	}
	sess, err := s.actions().Find(ctx, previous.TerminalID)
	if err != nil || sess.ConversationID != previous.SessionID {
		return
	}
	_, _ = s.actions().SendIfIdle(ctx, sess.ID, notice)
}

var errWorkBotUnavailable = errors.New("the Bot host is not running")

func (s *Server) refreshWorkAutoCloseViewer(ctx context.Context, row session.Session, lease time.Duration) {
	if line, ok := cloudLines.Load(s.cfg.Dir); ok {
		if probe, ok := line.(interface {
			ProbeSessionViewer(context.Context, string, time.Duration)
		}); ok {
			probe.ProbeSessionViewer(ctx, row.ID, lease)
		}
	}
}

func (s *Server) externalWorkViewerRefusal(ctx context.Context, row session.Session, lease time.Duration) string {
	if line, ok := cloudLines.Load(s.cfg.Dir); ok {
		if presence, known := line.(interface {
			MayHaveSessionViewer(string, time.Duration) bool
		}); !known || presence.MayHaveSessionViewer(row.ID, lease) {
			return "cloud_viewer_present_or_unknown"
		}
	}
	for _, host := range s.TerminalHosts() {
		if host.Name() != string(row.Backend) {
			continue
		}
		if presence, ok := host.(interface {
			SessionAttached(context.Context, session.Session) (bool, bool)
		}); ok {
			attached, known := presence.SessionAttached(ctx, row)
			if !known || attached {
				return "terminal_viewer_present_or_unknown"
			}
			return ""
		}
	}
	return "terminal_viewer_unknown"
}

func (s *Server) refreshWorkViewer(ctx context.Context, row session.Session) {
	if hook := s.workHooks().RefreshWorkViewer; hook != nil {
		hook(ctx, row)
	}
}

func (s *Server) sessionTodoConversation(ctx context.Context, terminal string, forRead bool) (string, error) {
	if hook := s.workHooks().TodoConversation; hook != nil {
		return hook(ctx, terminal, forRead)
	}
	return "", &app.WorkError{Status: http.StatusConflict, Code: "session_unavailable",
		Message: "The Session is unavailable or has no conversation id."}
}

func (s *Server) rootReminderTail(row session.Session) string {
	if hook := s.workHooks().RootReminderTail; hook != nil {
		return hook(row)
	}
	return ""
}

func (s *Server) settleAwaitedAssignments(ctx context.Context) {
	if hook := s.workHooks().SettleAwaitedAssignments; hook != nil {
		hook(ctx)
	}
}

// ResolveSquadLaunch reads the versioned snapshot for one Session start.
func (s *Server) ResolveSquadLaunch(ctx context.Context, personaID, projectPath string) (squad.LaunchSnapshot, error) {
	if squad := s.squadRuntime(); squad != nil {
		return squad.ResolveLaunch(ctx, personaID, projectPath)
	}
	return squad.LaunchSnapshot{}, errSquadUnavailable
}

func (s *Server) requireSquadWorkActor(w http.ResponseWriter, r *http.Request, conversationID string) bool {
	if squad := s.squadRuntime(); squad != nil {
		return squad.RequireWorkActor(w, r, conversationID)
	}
	writeRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The Session actor could not be checked.")
	return false
}
