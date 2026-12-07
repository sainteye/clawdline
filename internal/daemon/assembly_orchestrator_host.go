package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func (part *coordinationAssembly) screen(ctx context.Context) []ownrecords.OnScreen {
	s := part.server
	if svc := s.sessionService(); svc != nil {
		return svc.ScreenSessions(ctx)
	}
	return daemonports.OnScreenSessions(s.reading(ctx).Sessions)
}

// OrchestratorHostPorts returns callbacks shared with the remaining core handlers.
func (part *coordinationAssembly) OrchestratorHostPorts() daemonports.OrchestratorHostPorts {
	s := part.server
	return daemonports.OrchestratorHostPorts{
		Screen: s.screen, FirstTaskPage: func() (contract.TaskList, error) { return s.sessionProducts().TaskList() },
		PublishedSessions: s.orchestratorPublishedSessions, BoardTitles: s.ownBoardTitles,
		ItemLandings: s.itemLandings, WorkCloseAmendment: s.brokerWorkCloseAmendment,
		Quota: func(assistant string, at time.Time) limits.Quota { return s.quotaReader().Quota(assistant, at) },
		SettleAssignments: func(ctx context.Context) {
			if settle := s.workHooks().SettleAwaitedAssignments; settle != nil {
				settle(ctx)
			}
		},
		RunScheduledCloses: s.runScheduledCloses,
		RunWorkAutoClose: func(ctx context.Context, tick time.Duration) {
			if run := s.workHooks().RunAutoClose; run != nil {
				run(ctx, tick)
			}
		},
		SendGateFeedback: func(ctx context.Context, target, body string) error {
			_, err := s.actions().SendIfIdle(ctx, target, body)
			return err
		},
		GateOwnerLive: func(ctx context.Context, target string) bool {
			_, err := s.actions().Find(ctx, target)
			return err == nil
		},
	}
}

func (part *coordinationAssembly) orchestratorPublishedSessions(ctx context.Context, inv session.Inventory) daemonports.PublishedSessions {
	s := part.server
	snap := s.sessionsPayloadFrom(ctx, inv)
	out := daemonports.PublishedSessions{At: snap.At, Rows: make([]daemonports.PublishedSession, 0, len(snap.Sessions))}
	for _, row := range snap.Sessions {
		out.Rows = append(out.Rows, daemonports.PublishedSession{SessionRow: row.SessionRow, PersonNeeded: row.WorkPersonNeeded})
	}
	return out
}

// SetOrchestratorBroker connects the broker to core callers during daemon construction.
func (part *coordinationAssembly) SetOrchestratorBroker(b *orchestrator.Broker) {
	s := part.server
	s.broker = b
}

func (part *coordinationAssembly) tasksPayload(ctx context.Context, cursor, limit int) (contract.TaskList, error) {
	s := part.server
	if page := s.orchestratorHooks().TaskPage; page != nil {
		return page(ctx, cursor, limit)
	}
	return contract.TaskList{}, errOrchestratorRecordsUnavailable
}

func (part *coordinationAssembly) ownOverlay(ctx context.Context, lives []ownrecords.Live) (ownrecords.Own, error) {
	s := part.server
	if read := s.orchestratorHooks().OwnOverlay; read != nil {
		return read(ctx, lives)
	}
	return ownrecords.Own{}, errOrchestratorRecordsUnavailable
}

func (part *coordinationAssembly) ownOverlayOf(ctx context.Context, lives []ownrecords.Live, tasks []orchestrator.Record,
	unreadable []orchestrator.Unreadable, readErr error) (ownrecords.Own, error) {
	s := part.server
	if read := s.orchestratorHooks().OwnOverlayOf; read != nil {
		return read(ctx, lives, tasks, unreadable, readErr)
	}
	return ownrecords.Own{}, errOrchestratorRecordsUnavailable
}

func (part *coordinationAssembly) lifecycleEvidence() projects.TaskEvidence {
	s := part.server
	if read := s.orchestratorHooks().LifecycleEvidence; read != nil {
		return read()
	}
	return projects.TaskEvidence{}
}

func (part *coordinationAssembly) taskProjectDirs() []string {
	s := part.server
	if read := s.orchestratorHooks().TaskProjectDirs; read != nil {
		return read()
	}
	return nil
}

var errOrchestratorRecordsUnavailable = errors.New("orchestrator records are not attached")
