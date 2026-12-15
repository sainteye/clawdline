package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

type workAssembly struct {
	host         daemonHost
	ext          *featureBindings
	sessions     *sessionAssembly
	lifecycle    *sessionLifecycleAssembly
	orchestrator *orchestratorAssembly
	projects     *projectsAssembly
	configCloud  *configCloudAssembly
	integrations *integrationsAssembly
}

var errWorkBotUnavailable = errors.New("the Bot host is not running")

func (a *workAssembly) runtime() daemonports.WorkRuntime {
	cfg := a.host.config()
	rt := daemonports.WorkRuntime{
		Store:              a.host.storeHandle(),
		Reading:            a.host.reading,
		FindSession:        a.sessions.find,
		FindSessionForRead: a.sessions.findForRead,
		RelayRun:           a.orchestrator.relayRun,
		ProductLanguage:    a.configCloud.productLanguage,
		PushEnabled:        func() bool { return a.configCloud.notificationEnabled("push_on_board_decision") },
		PushDecision: func(ctx context.Context, title, body, tag string) (int, int, error) {
			d, err := a.configCloud.pushSend(ctx, title, body, "", tag, "")
			return d.Sent, d.Failed, err
		},
		DecisionClosed: func(ctx context.Context, c app.DecisionClosure) {
			a.tellFormerOwner(ctx, c.Owner, c.Notice())
		},
		WaitingWorkUnits: func() int {
			if a.ext != nil && a.ext.observability != nil {
				return a.ext.observability.WorkUnitsWaiting()
			}
			return 0
		},
		CloudMachineID: func() string {
			if line, ok := httptransport.RegisteredCloudLine(a.host.config().Dir); ok {
				return line.Status().MachineID
			}
			return ""
		},
		SecretPending: func(id, conversation string) bool {
			return a.ext != nil && a.ext.configOps.SecretPending != nil && a.ext.configOps.SecretPending(id, conversation)
		},
		SubmitSecret: func(w http.ResponseWriter, r *http.Request, conversation, id, actor string) {
			if a.ext != nil && a.ext.configOps.SubmitSecretHandoff != nil {
				a.ext.configOps.SubmitSecretHandoff(w, r, conversation, id, actor)
				return
			}
			httptransport.WriteNoSuchRoute(w, r)
		},
		ClaimSecret: func(w http.ResponseWriter, r *http.Request, conversation string) {
			if a.ext != nil && a.ext.configOps.ClaimSecretHandoff != nil {
				a.ext.configOps.ClaimSecretHandoff(w, r, conversation)
				return
			}
			httptransport.WriteNoSuchRoute(w, r)
		},
		FreshReading:        a.host.freshReading,
		LiveProjectSessions: a.projects.liveProjectSessions,
		ProjectCatalog:      a.projects.projectCatalogFrom,
		FindProject:         a.projects.workV2Project,
		AgentSessions: func(w http.ResponseWriter, r *http.Request, parts []string) {
			if lc := a.host.lifecycleSvc(); lc != nil {
				lc.AgentSessions(w, r, parts)
				return
			}
			httptransport.WriteNoSuchRoute(w, r)
		},
		Actions:               a.sessions.actions,
		Coordinator:           a.orchestrator.machineCoordinator,
		RequireSquadWorkActor: a.integrations.requireSquadWorkActor,
		ResolveSquadLaunch:    a.integrations.resolveSquadLaunch,
		DecisionAuthority: func(ctx context.Context, conversation, offer string, age time.Duration) (pa.DecisionAuthority, error) {
			if a.ext != nil && a.ext.projectAssistants != nil {
				return a.ext.projectAssistants.DecisionAuthority(ctx, conversation, offer, age)
			}
			return pa.DecisionAuthority{}, errWorkBotUnavailable
		},
		SessionDisplayLabel: a.lifecycle.displayLabel,
		SessionTail: func(item session.Session) (transcript.Page, error) {
			if a.ext != nil && a.ext.sessionFeatures.SessionTail != nil {
				return a.ext.sessionFeatures.SessionTail(item)
			}
			return transcript.Page{}, transcript.ErrNoRecord
		},
		IssueRun: a.orchestrator.issueRun,
		IssueSyncTarget: func(w http.ResponseWriter, r *http.Request, path string, req *workv2.IssueSyncRequest) (*work.IssueTarget, bool) {
			if req == nil {
				return nil, true
			}
			if a.ext != nil && a.ext.projectsOps != nil {
				return a.ext.projectsOps.IssueSyncTarget(w, r, path, req)
			}
			httptransport.WriteNoSuchRoute(w, r)
			return nil, false
		},
		WakeIssueSync: func() {
			if a.ext != nil && a.ext.projectsOps != nil {
				a.ext.projectsOps.WakeIssueSync()
			}
		},
		Receipted: daemonports.ReceiptedOver(a.host.storeHandle().Tasks.Receipts),
		Close: daemonports.WorkCloseRuntime{
			StateDir:         cfg.Dir,
			ReminderLanguage: func() string { return daemonports.AgentLanguage(a.host.config().Dir) },
			ReviewSettled: func(ctx context.Context, link pa.WorkLink, requested bool) bool {
				return a.ext != nil && a.ext.projectAssistants != nil && a.ext.projectAssistants.WorkReviewSettled(ctx, link, requested)
			},
			AuditClose: func(ctx context.Context, actor, terminal string) (daemonports.WorkCloseAudit, string) {
				audit, refusal := a.lifecycle.agentAuditClose(ctx, actor, terminal)
				if refusal != nil {
					return audit, refusal.code
				}
				return audit, ""
			},
			CloseAudited: func(ctx context.Context, actor string, target session.Session) (session.Session, error) {
				return a.sessions.closeActionsAs(actor).CloseAudited(ctx, target)
			},
			RecordAuditedRootClosure: a.sessions.recordAuditedRootClosure,
			RecordCloseEvent: func(ctx context.Context, kind, terminal string, payload map[string]any) {
				if lc := a.host.lifecycleSvc(); lc != nil {
					lc.RecordCloseEvent(ctx, kind, terminal, payload)
				}
			},
			RefreshWorkAutoCloseViewer: a.refreshAutoCloseViewer,
			ExternalViewerRefusal:      a.externalViewerRefusal,
			Git: func() daemonports.WorkCloseGit {
				if broker := a.host.brokerHandle(); broker != nil {
					return broker.Ledger.Resources.Git
				}
				return nil
			},
			Version: a.host.httpServer().Version,
			RunningCommit: func() string {
				if rel := a.integrations.releaseUpdater(); rel != nil {
					return rel.Status().Running.Stamp
				}
				return ""
			},
		},
	}
	if a.ext != nil {
		rt.RunIntent = a.ext.sessionFeatures.RunIntent
	}
	if broker := a.host.brokerHandle(); broker != nil {
		rt.Broker = daemonports.NewWorkBroker(broker)
	}
	return rt
}

func (a *workAssembly) workV2() *app.WorkSystemV2 {
	if a.ext != nil && a.ext.work.WorkSystem != nil {
		return a.ext.work.WorkSystem()
	}
	return app.NewWorkSystemV2WithRepository(daemonports.NewWorkV2Repository(a.host.storeHandle()))
}

func (a *workAssembly) heardFrom(sess session.Session) {
	if a.ext != nil && a.ext.work.HeardFrom != nil {
		a.ext.work.HeardFrom(sess)
	}
}

func (a *workAssembly) viewerChanged() {
	if a.ext != nil && a.ext.work.WorkViewerChanged != nil {
		a.ext.work.WorkViewerChanged()
	}
}

func (a *workAssembly) viewSession(id string, at time.Time) {
	if a.ext != nil && a.ext.work.ViewSession != nil {
		a.ext.work.ViewSession(id, at)
	}
}

func (a *workAssembly) autoCloseViewer(ctx context.Context, row session.Session) string {
	if a.ext != nil && a.ext.work.WorkAutoCloseViewer != nil {
		return a.ext.work.WorkAutoCloseViewer(ctx, row)
	}
	return "terminal_viewer_unknown"
}

func (a *workAssembly) tellFormerOwner(ctx context.Context, previous work.AssignmentV2, notice string) {
	if previous.TerminalID == "" {
		return
	}
	sess, err := a.sessions.actions().Find(ctx, previous.TerminalID)
	if err != nil || sess.ConversationID != previous.SessionID {
		return
	}
	_, _ = a.sessions.actions().SendIfIdle(ctx, sess.ID, notice)
}

func (a *workAssembly) refreshAutoCloseViewer(ctx context.Context, row session.Session, lease time.Duration) {
	if a.ext != nil && a.ext.cloudPublish != nil {
		a.ext.cloudPublish.ProbeSessionViewer(ctx, row.ID, lease)
	}
}

func (a *workAssembly) externalViewerRefusal(ctx context.Context, row session.Session, lease time.Duration) string {
	cloudUnknown := false
	if a.ext != nil && a.ext.cloudPublish != nil {
		watching, known := a.ext.cloudPublish.MayHaveSessionViewer(row.ID, lease)
		if watching {
			return "cloud_viewer_present"
		}
		cloudUnknown = !known
	} else if line, ok := httptransport.RegisteredCloudLine(a.host.config().Dir); ok && !httptransport.CloudRuntimeBlocked(line) {
		st := line.Status()
		cloudUnknown = st.Enabled && st.Configured
	}
	terminalKnown := false
	for _, host := range a.host.sessionProviders().TerminalHosts() {
		if host.Name() != string(row.Backend) {
			continue
		}
		if presence, ok := host.(interface {
			SessionAttached(context.Context, session.Session) (bool, bool)
		}); ok {
			attached, known := presence.SessionAttached(ctx, row)
			if attached {
				return "terminal_viewer_present"
			}
			terminalKnown = known
		}
		break
	}
	switch {
	case cloudUnknown:
		return "cloud_viewer_unknown"
	case !terminalKnown:
		return "terminal_viewer_unknown"
	default:
		return ""
	}
}

func (a *workAssembly) settleAwaitedAssignments(ctx context.Context) {
	if a.ext != nil && a.ext.work.SettleAwaitedAssignments != nil {
		a.ext.work.SettleAwaitedAssignments(ctx)
	}
}
