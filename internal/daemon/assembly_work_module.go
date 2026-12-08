package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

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
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

// WorkRuntime exposes the live dependencies used by the work module.
func WorkRuntime(s *Server) daemonports.WorkRuntime {
	rt := daemonports.WorkRuntime{
		Store:   s.store,
		Reading: s.Reading,
		FindSession: func(ctx context.Context, id string) (session.Session, error) {
			return FindSession(s, ctx, id)
		},
		FindSessionForRead: func(ctx context.Context, id string) (session.Session, error) {
			return FindSessionForRead(s, ctx, id)
		},
		RelayRun: func(ctx context.Context, id string) (*work.Run, error) {
			return relayRun(s, ctx, id)
		},
		ProductLanguage: func() string {
			return productLanguage(s)
		},
		PushEnabled: func() bool { return notificationEnabled(s, "push_on_board_decision") },
		PushDecision: func(ctx context.Context, title, body, tag string) (int, int, error) {
			d, err := PushSend(s, ctx, title, body, "", tag, "")
			return d.Sent, d.Failed, err
		},
		DecisionClosed: func(ctx context.Context, c app.DecisionClosure) {
			tellFormerOwner(s, ctx, c.Owner, c.Notice())
		},
		WaitingWorkUnits: func() int {
			return workUnitsWaiting(s)
		},
		CloudMachineID: func() string {
			return noteCloudMachineID(s)
		},
		SecretPending: func(id, conversation string) bool {
			if pending := configOpsHooks(s).SecretPending; pending != nil {
				return pending(id, conversation)
			}
			return false
		},
		SubmitSecret: func(w http.ResponseWriter, r *http.Request, conversation, id, actor string) {
			if submit := configOpsHooks(s).SubmitSecretHandoff; submit != nil {
				submit(w, r, conversation, id, actor)
				return
			}
			httptransport.WriteNoSuchRoute(w, r)
		},
		ClaimSecret: func(w http.ResponseWriter, r *http.Request, conversation string) {
			if claim := configOpsHooks(s).ClaimSecretHandoff; claim != nil {
				claim(w, r, conversation)
				return
			}
			httptransport.WriteNoSuchRoute(w, r)
		},
		FreshReading: s.freshReading,
		LiveProjectSessions: func(ctx context.Context) session.Inventory {
			return liveProjectSessions(s, ctx)
		},
		ProjectCatalog: func(inv session.Inventory) map[string]workv2.ProjectWire {
			return projectCatalogFrom(s, inv)
		},
		FindProject: func(ctx context.Context, id string) (workv2.ProjectWire, bool) {
			return workV2Project(s, ctx, id)
		},

		AgentSessions: func(w http.ResponseWriter, r *http.Request, parts []string) {
			agentSessions(s, w, r, parts)
		},
		Actions: func() app.Actions {
			return actions(s)
		},
		Coordinator: func() *app.Coordinator {
			return machineCoordinator(s)
		},
		RequireSquadWorkActor: func(w http.ResponseWriter, r *http.Request, conversationID string) bool {
			return requireSquadWorkActor(s, w, r, conversationID)
		},
		ResolveSquadLaunch: func(ctx context.Context, personaID string, projectPath string) (squad.LaunchSnapshot, error) {
			return ResolveSquadLaunch(s, ctx, personaID, projectPath)
		},
		DecisionAuthority: func(ctx context.Context, conversation string, offer string, age time.Duration) (pa.DecisionAuthority, error) {
			return workDecisionAuthority(s, ctx, conversation, offer, age)
		},

		SessionDisplayLabel: func(ctx context.Context, item session.Session) string {
			return sessionDisplayLabel(s, ctx, item)
		},
		SessionTail: func(item session.Session) (transcript.Page, error) {
			if tail := sessionFeaturesHooks(s).SessionTail; tail != nil {
				return tail(item)
			}
			return transcript.Page{}, transcript.ErrNoRecord
		},
		IssueRun: func(ctx context.Context, r *http.Request, sess session.Session, text string) {
			issueRun(s, ctx, r, sess, text)
		},
		IssueSyncTarget: func(w http.ResponseWriter, r *http.Request, path string, req *workv2.IssueSyncRequest) (*work.IssueTarget, bool) {
			return issueSyncTarget(s, w, r, path, req)
		},
		WakeIssueSync: func() {
			wakeIssueSync(s)
		},
		Receipted: daemonports.ReceiptedOver(s.store.Tasks.Receipts),
		RunIntent: sessionFeaturesHooks(s).RunIntent,

		Close: daemonports.WorkCloseRuntime{
			StateDir:         s.cfg.Dir,
			ReminderLanguage: func() string { return daemonports.AgentLanguage(s.cfg.Dir) },
			ReviewSettled: func(ctx context.Context, link pa.WorkLink, requested bool) bool {
				return workReviewSettled(s, ctx, link, requested)
			},
			AuditClose: func(ctx context.Context, actor string, terminal string) (daemonports.WorkCloseAudit, string) {
				return auditWorkClose(s, ctx, actor, terminal)
			},

			CloseAudited: func(ctx context.Context, actor string, target session.Session) (session.Session, error) {
				return closeAuditedWork(s, ctx, actor, target)
			},

			RecordAuditedRootClosure: func(ctx context.Context, audit daemonports.WorkCloseAudit, closed session.Session, method string) error {
				return recordAuditedRootClosure(s, ctx, audit, closed, method)
			},

			RecordCloseEvent: func(ctx context.Context, kind string, terminal string, payload map[string]any) {
				recordCloseEvent(s, ctx, kind, terminal, payload)
			},

			RefreshWorkAutoCloseViewer: func(ctx context.Context, row session.Session, lease time.Duration) {
				refreshWorkAutoCloseViewer(s, ctx, row, lease)
			},

			ExternalViewerRefusal: func(ctx context.Context, row session.Session, lease time.Duration) string {
				return externalWorkViewerRefusal(s, ctx, row, lease)
			},

			Git: func() daemonports.WorkCloseGit {
				if s.broker == nil {
					return nil
				}
				return s.broker.Resources.Git
			},

			Version: s.Version,

			RunningCommit: func() string {
				return runningWorkCommit(s)
			},
		},
	}
	if s.broker != nil {
		rt.Broker = s.broker
	}
	return rt
}

func noteCloudMachineID(s *Server) string {
	if line, ok := httptransport.RegisteredCloudLine(s.cfg.Dir); ok {
		return line.Status().MachineID
	}
	return ""
}

func boardTitles(s *Server, ctx context.Context, projectPath, assistant string, conversations []string,
	known []orchestrator.RootAssignment) (map[string]ownrecords.BoardTitle, error) {
	if hook := workHooks(s).BoardTitles; hook != nil {
		return hook(ctx, projectPath, assistant, conversations, known)
	}
	return nil, nil
}

func ownBoardTitles(s *Server, ctx context.Context, lives []ownrecords.Live, known []orchestrator.RootAssignment) []ownrecords.BoardTitle {
	if hook := workHooks(s).OwnBoardTitles; hook != nil {
		return hook(ctx, lives, known)
	}
	return nil
}

func sessionTodos(s *Server, w http.ResponseWriter, r *http.Request, id string) {
	if hook := workHooks(s).SessionTodos; hook != nil {
		hook(w, r, id)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}

func sessionTodosRead(s *Server, w http.ResponseWriter, r *http.Request, id string) {
	if hook := workHooks(s).SessionTodosRead; hook != nil {
		hook(w, r, id)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}

func heardFrom(s *Server, sess session.Session) {
	if hook := workHooks(s).HeardFrom; hook != nil {
		hook(sess)
	}
}

func proposalDiagnostics(s *Server, ctx context.Context) *contract.ProposalDiagnostics {
	if hook := workHooks(s).ProposalDiagnostics; hook != nil {
		return hook(ctx)
	}
	return nil
}

func workDecisionAuthority(s *Server, ctx context.Context, conversation, offer string, age time.Duration) (pa.DecisionAuthority, error) {
	if bots := projectAssistantRuntime(s); bots != nil {
		return bots.DecisionAuthority(ctx, conversation, offer, age)
	}
	return pa.DecisionAuthority{}, errWorkBotUnavailable
}

func workReviewSettled(s *Server, ctx context.Context, link pa.WorkLink, requested bool) bool {
	bots := projectAssistantRuntime(s)
	return bots != nil && bots.WorkReviewSettled(ctx, link, requested)
}

func auditWorkClose(s *Server, ctx context.Context, actor, terminal string) (daemonports.WorkCloseAudit, string) {
	audit, refusal := agentAuditClose(s, ctx, actor, terminal)
	if refusal != nil {
		return audit, refusal.code
	}
	return audit, ""
}

func closeAuditedWork(s *Server, ctx context.Context, actor string, target session.Session) (session.Session, error) {
	return closeActionsAs(s, actor).CloseAudited(ctx, target)
}

func runningWorkCommit(s *Server) string {
	if rel := ReleaseUpdater(s); rel != nil {
		return rel.Status().Running.Stamp
	}
	return ""
}

func workV2(s *Server) *app.WorkSystemV2 {
	if hook := workHooks(s).WorkSystem; hook != nil {
		return hook()
	}
	return app.NewWorkSystemV2WithRepository(daemonports.NewWorkV2Repository(s.store))
}

func workViewerChanged(s *Server) {
	if hook := workHooks(s).WorkViewerChanged; hook != nil {
		hook()
	}
}

func viewWorkSession(s *Server, id string, at time.Time) {
	if hook := workHooks(s).ViewSession; hook != nil {
		hook(id, at)
	}
}

func workViewerReading(s *Server) capacity.Reading {
	if hook := workHooks(s).ViewerReading; hook != nil {
		return hook()
	}
	return capacity.Reading{Known: true}
}

func workAutoCloseViewer(s *Server, ctx context.Context, row session.Session) string {
	if hook := workHooks(s).WorkAutoCloseViewer; hook != nil {
		return hook(ctx, row)
	}
	return "terminal_viewer_unknown"
}

func rootCloseReport(s *Server, ctx context.Context, a orchestrator.RootAssignment, row session.Session, run int64, legacy bool) (daemonports.WorkRootCloseReport, time.Time, string) {
	if hook := workHooks(s).RootCloseReport; hook != nil {
		return hook(ctx, a, row, run, legacy)
	}
	return daemonports.WorkRootCloseReport{}, time.Time{}, "work_report_unreadable"
}

func childCloseProof(s *Server, ctx context.Context, r orchestrator.Record, row session.Session, run store.Event) string {
	if hook := workHooks(s).ChildCloseProof; hook != nil {
		return hook(ctx, r, row, run)
	}
	return "work_report_execution_unknown"
}

func addUnacknowledgedCompletions(s *Server, ctx context.Context, answer map[string]any, conversation string) {
	if hook := workHooks(s).AddUnacknowledgedCompletions; hook != nil {
		hook(ctx, answer, conversation)
	}
}

func tellFormerOwner(s *Server, ctx context.Context, previous work.AssignmentV2, notice string) {
	if previous.TerminalID == "" {
		return
	}
	sess, err := actions(s).Find(ctx, previous.TerminalID)
	if err != nil || sess.ConversationID != previous.SessionID {
		return
	}
	_, _ = actions(s).SendIfIdle(ctx, sess.ID, notice)
}

var errWorkBotUnavailable = errors.New("the Bot host is not running")

func refreshWorkAutoCloseViewer(s *Server, ctx context.Context, row session.Session, lease time.Duration) {
	if s.ext != nil && s.ext.cloudPublish != nil {
		s.ext.cloudPublish.ProbeSessionViewer(ctx, row.ID, lease)
	}
	if line, ok := httptransport.RegisteredCloudLine(s.cfg.Dir); ok {
		if probe, ok := line.(interface {
			ProbeSessionViewer(context.Context, string, time.Duration)
		}); ok {
			probe.ProbeSessionViewer(ctx, row.ID, lease)
		}
	}
}

func externalWorkViewerRefusal(s *Server, ctx context.Context, row session.Session, lease time.Duration) string {
	if s.ext != nil && s.ext.cloudPublish != nil {
		if watching, wired := s.ext.cloudPublish.MayHaveSessionViewer(row.ID, lease); wired {
			if watching {
				return "cloud_viewer_present_or_unknown"
			}
		} else if line, ok := httptransport.RegisteredCloudLine(s.cfg.Dir); ok {
			if presence, known := line.(interface {
				MayHaveSessionViewer(string, time.Duration) bool
			}); !known || presence.MayHaveSessionViewer(row.ID, lease) {
				return "cloud_viewer_present_or_unknown"
			}
		}
	} else if line, ok := httptransport.RegisteredCloudLine(s.cfg.Dir); ok {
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

func refreshWorkViewer(s *Server, ctx context.Context, row session.Session) {
	if hook := workHooks(s).RefreshWorkViewer; hook != nil {
		hook(ctx, row)
	}
}

func sessionTodoConversation(s *Server, ctx context.Context, terminal string, forRead bool) (string, error) {
	if hook := workHooks(s).TodoConversation; hook != nil {
		return hook(ctx, terminal, forRead)
	}
	return "", &app.WorkError{Status: http.StatusConflict, Code: "session_unavailable",
		Message: "The Session is unavailable or has no conversation id."}
}

func rootReminderTail(s *Server, row session.Session) string {
	if hook := workHooks(s).RootReminderTail; hook != nil {
		return hook(row)
	}
	return ""
}

func settleAwaitedAssignments(s *Server, ctx context.Context) {
	if hook := workHooks(s).SettleAwaitedAssignments; hook != nil {
		hook(ctx)
	}
}

// ResolveSquadLaunch reads the versioned snapshot for one Session start.
func ResolveSquadLaunch(s *Server, ctx context.Context, personaID, projectPath string) (squad.LaunchSnapshot, error) {
	if squad := squadRuntime(s); squad != nil {
		return squad.ResolveLaunch(ctx, personaID, projectPath)
	}
	return squad.LaunchSnapshot{}, errSquadUnavailable
}

func requireSquadWorkActor(s *Server, w http.ResponseWriter, r *http.Request, conversationID string) bool {
	if squad := squadRuntime(s); squad != nil {
		return squad.RequireWorkActor(w, r, conversationID)
	}
	httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The Session actor could not be checked.")
	return false
}
