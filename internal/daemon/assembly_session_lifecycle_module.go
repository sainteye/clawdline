package daemon

import (
	"context"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func (part *sessionAssembly) SessionLifecycleRuntime() daemonports.SessionLifecycleRuntime {
	s := part.server
	rt := daemonports.SessionLifecycleRuntime{
		Store: s.store, Reading: s.reading, FreshReading: s.freshReading,
		CloseEvidence:            s.sessionCloseEvidence,
		Actions:                  func() daemonports.SessionLifecycleActions { return s.actions() },
		CloseActions:             func(actor string) daemonports.SessionLifecycleCloseActions { return s.closeActionsAs(actor) },
		RecordAuditedRootClosure: s.recordAuditedRootClosure, RecordRootClosure: s.recordRootClosure,
		AddUnacknowledgedCompletions: s.addUnacknowledgedCompletions,
		RootCloseReport:              s.rootCloseReport, ChildCloseProof: s.childCloseProof,
		RefreshWorkViewer: s.refreshWorkViewer, WorkAutoCloseViewer: s.workAutoCloseViewer,
		WorkViewerChanged: s.workViewerChanged,
		OpenDeliveredTodos: func(ctx context.Context, conversation string) ([]work.DirectTodoV2, bool, error) {
			return s.workV2().OpenDeliveredTodos(ctx, conversation)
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
		MachineID: s.cloudExecutionMachine, LiveOf: daemonports.SessionLive,
	}
	if s.broker != nil {
		rt.Broker = s.broker
	}
	if s.ReadingSource() != nil {
		rt.RecentReading = s.ReadingSource().ScannedWithin
	}
	return rt
}

func (part *sessionAssembly) sessionCloseEvidence(ctx context.Context, inv session.Inventory, terminal string) (daemonports.SessionCloseEvidence, bool) {
	s := part.server
	rows := s.sessionsPayloadFrom(ctx, inv).Sessions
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
