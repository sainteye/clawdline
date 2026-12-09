package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type orchestratorAssembly struct {
	host         daemonHost
	ext          *featureBindings
	sessions     *sessionAssembly
	lifecycle    *sessionLifecycleAssembly
	work         *workAssembly
	projects     *projectsAssembly
	configCloud  *configCloudAssembly
	integrations *integrationsAssembly
}

func (a *orchestratorAssembly) screen(ctx context.Context) []ownrecords.OnScreen {
	if svc := a.sessions.service(); svc != nil {
		return svc.ScreenSessions(ctx)
	}
	return daemonports.OnScreenSessions(a.host.sessionProviders().Reading(ctx).Sessions)
}

func (a *orchestratorAssembly) hostPorts() daemonports.OrchestratorHostPorts {
	return daemonports.OrchestratorHostPorts{
		Screen:            a.screen,
		FirstTaskPage:     func() (contract.TaskList, error) { return a.sessions.products().TaskList() },
		PublishedSessions: a.publishedSessions,
		BoardTitles: func(ctx context.Context, lives []ownrecords.Live, known []model.RootAssignment) []ownrecords.BoardTitle {
			if a.ext != nil && a.ext.work.OwnBoardTitles != nil {
				return a.ext.work.OwnBoardTitles(ctx, lives, known)
			}
			return nil
		},
		ItemLandings: a.itemLandings,
		WorkCloseAmendment: func(w http.ResponseWriter, r *http.Request, id string) {
			if lc := a.host.lifecycleSvc(); lc != nil {
				lc.WorkCloseAmendment(w, r, id)
				return
			}
			httptransport.WriteNoSuchRoute(w, r)
		},
		Quota: func(assistant string, at time.Time) limits.Quota {
			return a.integrations.quotaReader().Quota(assistant, at)
		},
		SettleAssignments: a.work.settleAwaitedAssignments,
		RunScheduledCloses: func(ctx context.Context, tick time.Duration) {
			if lc := a.host.lifecycleSvc(); lc != nil {
				lc.RunScheduledCloses(ctx, tick)
			}
		},
		RunWorkAutoClose: func(ctx context.Context, tick time.Duration) {
			if a.ext != nil && a.ext.work.RunAutoClose != nil {
				a.ext.work.RunAutoClose(ctx, tick)
			}
		},
		SendGateFeedback: func(ctx context.Context, target, body string) error {
			_, err := a.sessions.actions().SendIfIdle(ctx, target, body)
			return err
		},
		GateOwnerLive: func(ctx context.Context, target string) bool {
			_, err := a.sessions.actions().Find(ctx, target)
			return err == nil
		},
	}
}

func (a *orchestratorAssembly) publishedSessions(ctx context.Context, inv session.Inventory) daemonports.PublishedSessions {
	snap := a.sessions.payloadFrom(ctx, inv)
	out := daemonports.PublishedSessions{At: snap.At, Rows: make([]daemonports.PublishedSession, 0, len(snap.Sessions))}
	for _, row := range snap.Sessions {
		out.Rows = append(out.Rows, daemonports.PublishedSession{SessionRow: row.SessionRow, PersonNeeded: row.WorkPersonNeeded})
	}
	return out
}

func (a *orchestratorAssembly) ownOverlay(ctx context.Context, lives []ownrecords.Live) (ownrecords.Own, error) {
	if a.ext != nil && a.ext.orchestrator.OwnOverlay != nil {
		return a.ext.orchestrator.OwnOverlay(ctx, lives)
	}
	return ownrecords.Own{}, errOrchestratorRecordsUnavailable
}

func (a *orchestratorAssembly) ownOverlayOf(ctx context.Context, lives []ownrecords.Live, tasks []brokerstate.Record,
	unreadable []outboxsvc.Unreadable, readErr error) (ownrecords.Own, error) {
	if a.ext != nil && a.ext.orchestrator.OwnOverlayOf != nil {
		return a.ext.orchestrator.OwnOverlayOf(ctx, lives, tasks, unreadable, readErr)
	}
	return ownrecords.Own{}, errOrchestratorRecordsUnavailable
}

var errOrchestratorRecordsUnavailable = errors.New("orchestrator records are not attached")
