package daemon

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func SessionLifecycleRuntime(s *Server) daemonports.SessionLifecycleRuntime {
	rt := daemonports.SessionLifecycleRuntime{
		Store: s.store, Reading: s.reading, FreshReading: s.freshReading,
		CloseEvidence: func(ctx context.Context, inv session.Inventory, terminal string) (daemonports.SessionCloseEvidence, bool) {
			return sessionCloseEvidence(s, ctx, inv, terminal)
		},
		Actions:      func() daemonports.SessionLifecycleActions { return actions(s) },
		CloseActions: func(actor string) daemonports.SessionLifecycleCloseActions { return closeActionsAs(s, actor) },
		RecordAuditedRootClosure: func(ctx context.Context, audit daemonports.WorkCloseAudit, closed session.Session, method string) error {
			return recordAuditedRootClosure(s, ctx, audit, closed, method)
		},
		RecordRootClosure: func(ctx context.Context, assignment string, closed session.Session, method string, forced bool) error {
			return recordRootClosure(s, ctx, assignment, closed, method, forced)
		},
		AddUnacknowledgedCompletions: func(ctx context.Context, answer map[string]any, conversation string) {
			addUnacknowledgedCompletions(s, ctx, answer, conversation)
		},
		RootCloseReport: func(ctx context.Context, a model.RootAssignment, row session.Session, run int64, legacy bool) (daemonports.WorkRootCloseReport, time.Time, string) {
			return rootCloseReport(s, ctx, a, row, run, legacy)
		},
		ChildCloseProof: func(ctx context.Context, r brokerstate.Record, row session.Session, run ledger.Event) string {
			return childCloseProof(s, ctx, r, row, run)
		},
		RefreshWorkViewer: func(ctx context.Context, row session.Session) {
			refreshWorkViewer(s, ctx, row)
		},
		WorkAutoCloseViewer: func(ctx context.Context, row session.Session) string {
			return workAutoCloseViewer(s, ctx, row)
		},
		WorkViewerChanged: func() {
			workViewerChanged(s)
		},
		OpenDeliveredTodos: func(ctx context.Context, conversation string) ([]work.DirectTodoV2, bool, error) {
			return workV2(s).OpenDeliveredTodos(ctx, conversation)
		},
		AgentPath: func(item session.Session, agent string) (string, bool) {
			if s.agents == nil {
				return "", false
			}
			return s.agents.AgentPath(item, agent)
		},
		AgentTranscriptPage: func(id string, item session.Session, path string, limit int, before int64) contract.TranscriptPage {
			if svc := s.sessionService(); svc != nil {
				return svc.AgentTranscriptPage(id, item, path, limit, before)
			}
			return contract.TranscriptPage{ID: id, Evidence: contract.EvidenceNone, Entries: []contract.TranscriptEntry{}}
		},
		MachineID: func() string {
			return cloudExecutionMachine(s)
		},
		LiveOf: daemonports.SessionLive,
	}
	if s.broker != nil {
		rt.Broker = s.broker
	}
	if s.ReadingSource() != nil {
		rt.RecentReading = s.ReadingSource().ScannedWithin
	}
	return rt
}

func sessionCloseEvidence(s *Server, ctx context.Context, inv session.Inventory, terminal string) (daemonports.SessionCloseEvidence, bool) {
	rows := sessionsPayloadFrom(s, ctx, inv).Sessions
	for i := range rows {
		row := &rows[i]
		if row.ID == terminal {
			evidence := daemonports.SessionCloseEvidence{Closeability: row.Closeability}
			if row.RootAssignment != nil {
				evidence.RootAssignment = row.RootAssignment.ID
			}
			return evidence, true
		}
	}
	return daemonports.SessionCloseEvidence{}, false
}
