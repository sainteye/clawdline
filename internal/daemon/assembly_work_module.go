package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	gitadapter "github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// WorkRuntime exposes the live dependencies used by the work module.
func (part *coordinationAssembly) WorkRuntime() daemonports.WorkRuntime {
	s := part.server
	rt := daemonports.WorkRuntime{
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
			httptransport.WriteNoSuchRoute(w, r)
		},
		ClaimSecret: func(w http.ResponseWriter, r *http.Request, conversation string) {
			if claim := s.configOpsHooks().ClaimSecretHandoff; claim != nil {
				claim(w, r, conversation)
				return
			}
			httptransport.WriteNoSuchRoute(w, r)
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
		Receipted:       daemonports.ReceiptedOver(s.store.Tasks.Receipts),
		RunIntent:       s.sessionFeaturesHooks().RunIntent,

		Close: daemonports.WorkCloseRuntime{
			StateDir:         s.cfg.Dir,
			ReminderLanguage: func() string { return daemonports.AgentLanguage(s.cfg.Dir) },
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

func (part *coordinationAssembly) noteCloudMachineID() string {
	s := part.server
	line, _ := httptransport.RegisteredCloudLine(s.cfg.Dir)
	if holder, ok := line.(httptransport.CloudPairingLine); ok {
		if pairing := holder.Pairing(); pairing != nil {
			return pairing.MachineID
		}
	}
	return ""
}

func (part *coordinationAssembly) boardTitles(ctx context.Context, projectPath, assistant string, conversations []string,
	known []orchestrator.RootAssignment) (map[string]ownrecords.BoardTitle, error) {
	s := part.server
	if hook := s.workHooks().BoardTitles; hook != nil {
		return hook(ctx, projectPath, assistant, conversations, known)
	}
	return nil, nil
}

func (part *coordinationAssembly) ownBoardTitles(ctx context.Context, lives []ownrecords.Live, known []orchestrator.RootAssignment) []ownrecords.BoardTitle {
	s := part.server
	if hook := s.workHooks().OwnBoardTitles; hook != nil {
		return hook(ctx, lives, known)
	}
	return nil
}

func (part *coordinationAssembly) sessionTodos(w http.ResponseWriter, r *http.Request, id string) {
	s := part.server
	if hook := s.workHooks().SessionTodos; hook != nil {
		hook(w, r, id)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}

func (part *coordinationAssembly) sessionTodosRead(w http.ResponseWriter, r *http.Request, id string) {
	s := part.server
	if hook := s.workHooks().SessionTodosRead; hook != nil {
		hook(w, r, id)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}

func (part *coordinationAssembly) humanInterventions() *app.HumanInterventions {
	s := part.server
	return app.NewHumanInterventions(&s.store.Work.Items, &s.store.Work.Workflow)
}

func (part *coordinationAssembly) heardFrom(sess session.Session) {
	s := part.server
	if hook := s.workHooks().HeardFrom; hook != nil {
		hook(sess)
	}
}

func (part *coordinationAssembly) proposalDiagnostics(ctx context.Context) *contract.ProposalDiagnostics {
	s := part.server
	if hook := s.workHooks().ProposalDiagnostics; hook != nil {
		return hook(ctx)
	}
	return nil
}

func (part *coordinationAssembly) workDecisionAuthority(ctx context.Context, conversation, offer string, age time.Duration) (pa.DecisionAuthority, error) {
	s := part.server
	if bots := s.projectAssistantRuntime(); bots != nil {
		return bots.DecisionAuthority(ctx, conversation, offer, age)
	}
	return pa.DecisionAuthority{}, errWorkBotUnavailable
}

func (part *coordinationAssembly) workReviewSettled(ctx context.Context, link pa.WorkLink, requested bool) bool {
	s := part.server
	bots := s.projectAssistantRuntime()
	return bots != nil && bots.WorkReviewSettled(ctx, link, requested)
}

func (part *coordinationAssembly) auditWorkClose(ctx context.Context, actor, terminal string) (daemonports.WorkCloseAudit, string) {
	s := part.server
	audit, refusal := s.agentAuditClose(ctx, actor, terminal)
	if refusal != nil {
		return audit, refusal.code
	}
	return audit, ""
}

func (part *coordinationAssembly) closeAuditedWork(ctx context.Context, actor string, target session.Session) (session.Session, error) {
	s := part.server
	return s.closeActionsAs(actor).CloseAudited(ctx, target)
}

func (part *coordinationAssembly) runningWorkCommit() string {
	s := part.server
	if rel := s.ReleaseUpdater(); rel != nil {
		return rel.Status().Running.Stamp
	}
	return ""
}

func (part *coordinationAssembly) workV2() *app.WorkSystemV2 {
	s := part.server
	if hook := s.workHooks().WorkSystem; hook != nil {
		return hook()
	}
	return app.NewWorkSystemV2WithRepository(daemonports.NewWorkV2Repository(s.store))
}

func (part *coordinationAssembly) workViewerChanged() {
	s := part.server
	if hook := s.workHooks().WorkViewerChanged; hook != nil {
		hook()
	}
}

func (part *coordinationAssembly) viewWorkSession(id string, at time.Time) {
	s := part.server
	if hook := s.workHooks().ViewSession; hook != nil {
		hook(id, at)
	}
}

func (part *coordinationAssembly) workViewerReading() capacity.Reading {
	s := part.server
	if hook := s.workHooks().ViewerReading; hook != nil {
		return hook()
	}
	return capacity.Reading{Known: true}
}

func (part *coordinationAssembly) workAutoCloseViewer(ctx context.Context, row session.Session) string {
	s := part.server
	if hook := s.workHooks().WorkAutoCloseViewer; hook != nil {
		return hook(ctx, row)
	}
	return "terminal_viewer_unknown"
}

func (part *coordinationAssembly) rootCloseReport(ctx context.Context, a orchestrator.RootAssignment, row session.Session, run int64, legacy bool) (daemonports.WorkRootCloseReport, time.Time, string) {
	s := part.server
	if hook := s.workHooks().RootCloseReport; hook != nil {
		return hook(ctx, a, row, run, legacy)
	}
	return daemonports.WorkRootCloseReport{}, time.Time{}, "work_report_unreadable"
}

func (part *coordinationAssembly) childCloseProof(ctx context.Context, r orchestrator.Record, row session.Session, run store.Event) string {
	s := part.server
	if hook := s.workHooks().ChildCloseProof; hook != nil {
		return hook(ctx, r, row, run)
	}
	return "work_report_execution_unknown"
}

func (part *coordinationAssembly) addUnacknowledgedCompletions(ctx context.Context, answer map[string]any, conversation string) {
	s := part.server
	if hook := s.workHooks().AddUnacknowledgedCompletions; hook != nil {
		hook(ctx, answer, conversation)
	}
}

func (part *coordinationAssembly) tellFormerOwner(ctx context.Context, previous work.AssignmentV2, notice string) {
	s := part.server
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

func (part *coordinationAssembly) refreshWorkAutoCloseViewer(ctx context.Context, row session.Session, lease time.Duration) {
	s := part.server
	if line, ok := httptransport.RegisteredCloudLine(s.cfg.Dir); ok {
		if probe, ok := line.(interface {
			ProbeSessionViewer(context.Context, string, time.Duration)
		}); ok {
			probe.ProbeSessionViewer(ctx, row.ID, lease)
		}
	}
}

func (part *coordinationAssembly) externalWorkViewerRefusal(ctx context.Context, row session.Session, lease time.Duration) string {
	s := part.server
	if line, ok := httptransport.RegisteredCloudLine(s.cfg.Dir); ok {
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

func (part *coordinationAssembly) refreshWorkViewer(ctx context.Context, row session.Session) {
	s := part.server
	if hook := s.workHooks().RefreshWorkViewer; hook != nil {
		hook(ctx, row)
	}
}

func (part *coordinationAssembly) sessionTodoConversation(ctx context.Context, terminal string, forRead bool) (string, error) {
	s := part.server
	if hook := s.workHooks().TodoConversation; hook != nil {
		return hook(ctx, terminal, forRead)
	}
	return "", &app.WorkError{Status: http.StatusConflict, Code: "session_unavailable",
		Message: "The Session is unavailable or has no conversation id."}
}

func (part *coordinationAssembly) rootReminderTail(row session.Session) string {
	s := part.server
	if hook := s.workHooks().RootReminderTail; hook != nil {
		return hook(row)
	}
	return ""
}

func (part *coordinationAssembly) settleAwaitedAssignments(ctx context.Context) {
	s := part.server
	if hook := s.workHooks().SettleAwaitedAssignments; hook != nil {
		hook(ctx)
	}
}

// ResolveSquadLaunch reads the versioned snapshot for one Session start.
func (part *coordinationAssembly) ResolveSquadLaunch(ctx context.Context, personaID, projectPath string) (squad.LaunchSnapshot, error) {
	s := part.server
	if squad := s.squadRuntime(); squad != nil {
		return squad.ResolveLaunch(ctx, personaID, projectPath)
	}
	return squad.LaunchSnapshot{}, errSquadUnavailable
}

func (part *coordinationAssembly) requireSquadWorkActor(w http.ResponseWriter, r *http.Request, conversationID string) bool {
	s := part.server
	if squad := s.squadRuntime(); squad != nil {
		return squad.RequireWorkActor(w, r, conversationID)
	}
	httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The Session actor could not be checked.")
	return false
}
