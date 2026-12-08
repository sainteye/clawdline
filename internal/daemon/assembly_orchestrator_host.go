package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func screen(s *Server, ctx context.Context) []ownrecords.OnScreen {
	if svc := s.sessionService(); svc != nil {
		return svc.ScreenSessions(ctx)
	}
	return daemonports.OnScreenSessions(s.reading(ctx).Sessions)
}

// OrchestratorHostPorts returns callbacks shared with the remaining core handlers.
func OrchestratorHostPorts(s *Server) daemonports.OrchestratorHostPorts {
	return daemonports.OrchestratorHostPorts{
		Screen: func(ctx context.Context) []ownrecords.OnScreen {
			return screen(s, ctx)
		},
		FirstTaskPage: func() (contract.TaskList, error) { return sessionProducts(s).TaskList() },
		PublishedSessions: func(ctx context.Context, inv session.Inventory) daemonports.PublishedSessions {
			return orchestratorPublishedSessions(s, ctx, inv)
		},
		BoardTitles: func(ctx context.Context, lives []ownrecords.Live, known []model.RootAssignment) []ownrecords.BoardTitle {
			return ownBoardTitles(s, ctx, lives, known)
		},
		ItemLandings: func(w http.ResponseWriter, r *http.Request, id string) {
			itemLandings(s, w, r, id)
		},
		WorkCloseAmendment: func(w http.ResponseWriter, r *http.Request, id string) {
			brokerWorkCloseAmendment(s, w, r, id)
		},
		Quota: func(assistant string, at time.Time) limits.Quota { return quotaReader(s).Quota(assistant, at) },
		SettleAssignments: func(ctx context.Context) {
			if settle := workHooks(s).SettleAwaitedAssignments; settle != nil {
				settle(ctx)
			}
		},
		RunScheduledCloses: func(ctx context.Context, tick time.Duration) {
			runScheduledCloses(s, ctx, tick)
		},
		RunWorkAutoClose: func(ctx context.Context, tick time.Duration) {
			if run := workHooks(s).RunAutoClose; run != nil {
				run(ctx, tick)
			}
		},
		SendGateFeedback: func(ctx context.Context, target, body string) error {
			_, err := actions(s).SendIfIdle(ctx, target, body)
			return err
		},
		GateOwnerLive: func(ctx context.Context, target string) bool {
			_, err := actions(s).Find(ctx, target)
			return err == nil
		},
	}
}

func orchestratorPublishedSessions(s *Server, ctx context.Context, inv session.Inventory) daemonports.PublishedSessions {
	snap := sessionsPayloadFrom(s, ctx, inv)
	out := daemonports.PublishedSessions{At: snap.At, Rows: make([]daemonports.PublishedSession, 0, len(snap.Sessions))}
	for _, row := range snap.Sessions {
		out.Rows = append(out.Rows, daemonports.PublishedSession{SessionRow: row.SessionRow, PersonNeeded: row.WorkPersonNeeded})
	}
	return out
}

// SetOrchestratorBroker connects the broker to core callers during daemon construction.
func SetOrchestratorBroker(s *Server, b *orchestrator.Broker) {
	s.broker = b
}

func tasksPayload(s *Server, ctx context.Context, cursor, limit int) (contract.TaskList, error) {
	if page := orchestratorHooks(s).TaskPage; page != nil {
		return page(ctx, cursor, limit)
	}
	return contract.TaskList{}, errOrchestratorRecordsUnavailable
}

func ownOverlay(s *Server, ctx context.Context, lives []ownrecords.Live) (ownrecords.Own, error) {
	if read := orchestratorHooks(s).OwnOverlay; read != nil {
		return read(ctx, lives)
	}
	return ownrecords.Own{}, errOrchestratorRecordsUnavailable
}

func ownOverlayOf(s *Server, ctx context.Context, lives []ownrecords.Live, tasks []brokerstate.Record,
	unreadable []outboxsvc.Unreadable, readErr error) (ownrecords.Own, error) {
	if read := orchestratorHooks(s).OwnOverlayOf; read != nil {
		return read(ctx, lives, tasks, unreadable, readErr)
	}
	return ownrecords.Own{}, errOrchestratorRecordsUnavailable
}

func lifecycleEvidence(s *Server) projects.TaskEvidence {
	if read := orchestratorHooks(s).LifecycleEvidence; read != nil {
		return read()
	}
	return projects.TaskEvidence{}
}

func taskProjectDirs(s *Server) []string {
	if read := orchestratorHooks(s).TaskProjectDirs; read != nil {
		return read()
	}
	return nil
}

var errOrchestratorRecordsUnavailable = errors.New("orchestrator records are not attached")
