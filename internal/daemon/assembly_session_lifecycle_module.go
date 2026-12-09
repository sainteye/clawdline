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

func (a *sessionLifecycleAssembly) runtime() daemonports.SessionLifecycleRuntime {
	rt := daemonports.SessionLifecycleRuntime{
		Store:        a.host.storeHandle(),
		Reading:      a.host.reading,
		FreshReading: a.host.freshReading,
		CloseEvidence: func(ctx context.Context, inv session.Inventory, terminal string) (daemonports.SessionCloseEvidence, bool) {
			return a.closeEvidence(ctx, inv, terminal)
		},
		Actions:                  func() daemonports.SessionLifecycleActions { return a.sessions.actions() },
		CloseActions:             func(actor string) daemonports.SessionLifecycleCloseActions { return a.sessions.closeActionsAs(actor) },
		RecordAuditedRootClosure: a.sessions.recordAuditedRootClosure,
		RecordRootClosure:        a.sessions.recordRootClosure,
		AddUnacknowledgedCompletions: func(ctx context.Context, answer map[string]any, conversation string) {
			if a.ext != nil && a.ext.work.AddUnacknowledgedCompletions != nil {
				a.ext.work.AddUnacknowledgedCompletions(ctx, answer, conversation)
			}
		},
		RootCloseReport: func(ctx context.Context, assignment model.RootAssignment, row session.Session, run int64, legacy bool) (daemonports.WorkRootCloseReport, time.Time, string) {
			if a.ext != nil && a.ext.work.RootCloseReport != nil {
				return a.ext.work.RootCloseReport(ctx, assignment, row, run, legacy)
			}
			return daemonports.WorkRootCloseReport{}, time.Time{}, "work_report_unreadable"
		},
		ChildCloseProof: func(ctx context.Context, r brokerstate.Record, row session.Session, run ledger.Event) string {
			if a.ext != nil && a.ext.work.ChildCloseProof != nil {
				return a.ext.work.ChildCloseProof(ctx, r, row, run)
			}
			return "work_report_execution_unknown"
		},
		RefreshWorkViewer: func(ctx context.Context, row session.Session) {
			if a.ext != nil && a.ext.work.RefreshWorkViewer != nil {
				a.ext.work.RefreshWorkViewer(ctx, row)
			}
		},
		WorkAutoCloseViewer: a.work.autoCloseViewer,
		WorkViewerChanged:   a.work.viewerChanged,
		OpenDeliveredTodos: func(ctx context.Context, conversation string) ([]work.DirectTodoV2, bool, error) {
			return a.work.workV2().OpenDeliveredTodos(ctx, conversation)
		},
		AgentPath: func(item session.Session, agent string) (string, bool) {
			if agents := a.host.subagents(); agents != nil {
				return agents.AgentPath(item, agent)
			}
			return "", false
		},
		AgentTranscriptPage: func(id string, item session.Session, path string, limit int, before int64) contract.TranscriptPage {
			if svc := a.sessions.service(); svc != nil {
				return svc.AgentTranscriptPage(id, item, path, limit, before)
			}
			return contract.TranscriptPage{ID: id, Evidence: contract.EvidenceNone, Entries: []contract.TranscriptEntry{}}
		},
		MachineID: a.cloudExecutionMachine,
		LiveOf:    daemonports.SessionLive,
	}
	if broker := a.host.brokerHandle(); broker != nil {
		rt.Broker = daemonports.NewSessionLifecycleBroker(broker)
	}
	if src := a.host.sessionProviders().ReadingSource(); src != nil {
		rt.RecentReading = src.ScannedWithin
	}
	return rt
}

func (a *sessionLifecycleAssembly) closeEvidence(ctx context.Context, inv session.Inventory, terminal string) (daemonports.SessionCloseEvidence, bool) {
	rows := a.sessions.payloadFrom(ctx, inv).Sessions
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
