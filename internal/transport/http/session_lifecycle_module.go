package http

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// SessionLifecycleService connects the lifecycle module to the shared route
// prefixes, broker, Session list and Cloud execution fence.
type SessionLifecycleService interface {
	HandleSessionRoute(http.ResponseWriter, *http.Request) bool
	AgentSessions(http.ResponseWriter, *http.Request, []string)
	SessionDelivery(http.ResponseWriter, *http.Request, string)
	WorkCloseAmendment(http.ResponseWriter, *http.Request, string)
	SessionCallbackOutput(http.ResponseWriter, *http.Request, string, string)
	RefuseOrdinaryShell(http.ResponseWriter, *http.Request) bool
	AuditClose(context.Context, string, string) (WorkCloseAudit, string)
	CloseBotRoot(context.Context, orchestrator.RootAssignment) error
	CancelBotRoot(context.Context, orchestrator.RootAssignment, string) error
	CloseBotChild(context.Context, orchestrator.Record) error
	RunScheduledCloses(context.Context, time.Duration)
	RecordCloseEvent(context.Context, string, string, map[string]any)
	ScheduledClosesReading() capacity.Reading
	StopHeavyCallbacks(context.Context, session.Session, string)
	RunningHeavyCallback(context.Context) (string, *contract.SessionHeavyWork, map[string]SessionLifecycleHeavyPlace)
	CallbackShells([]orchestrator.Record, []orchestrator.Unreadable, error, map[string]SessionLifecycleHeavyPlace) (map[string][]contract.SessionShell, bool)
	NoteLaunch(string)
	LaunchHoldCount() int
	ExecutionMachine() string
	ExecutionMemoReading() (int, int64)
	ObserveExecutions(context.Context, session.Inventory, []session.Session, []ownrecords.Live) map[string]string
	AdmitExecutionTarget(context.Context, string, string, string) error
	AdmitPinnedSessionRequest(http.ResponseWriter, *http.Request) bool
	AdmitPinnedTarget(http.ResponseWriter, *http.Request, string) bool
}

// SessionLifecycleBroker is the task evidence and receipts used by the module.
type SessionLifecycleBroker interface {
	Records(context.Context) ([]orchestrator.Record, []orchestrator.Unreadable, error)
	Record(context.Context, string) (orchestrator.Record, string, error)
	ReadInventory(context.Context, string, []string) (orchestrator.Inventory, error)
	RootAssignmentByID(context.Context, string) (orchestrator.RootAssignment, error)
	RequestBotRootClose(context.Context, orchestrator.RootAssignment, string) error
	RequestBotChildClose(context.Context, orchestrator.Record) error
	ProveWorkAutoCloseRoot(context.Context, orchestrator.RootAssignment, session.Session, string, string, string) string
	ReportSessionDeliveryWithReport(context.Context, string, string, string, orchestrator.SessionDeliveryLanding, session.ReportClose, []session.ReportFile) (orchestrator.SessionDelivery, error)
	Authenticate(context.Context, string, string) (orchestrator.Record, string, error)
	AmendWorkerClose(context.Context, string, string, session.ReportClose, int64) error
	ReadCallbackOutput(context.Context, string, string) (orchestrator.Record, orchestrator.CallbackOutput, error)
	LiveRecords(context.Context) ([]orchestrator.Record, error)
	CancelTask(context.Context, string, string, string, orchestrator.CancelCaller) (orchestrator.Cancelled, error)
	Leases(context.Context) ([]orchestrator.LeaseView, error)
}

type SessionLifecycleActions interface {
	Find(context.Context, string) (session.Session, error)
	FindForRead(context.Context, string) (session.Session, error)
	FreshReading(context.Context) session.Inventory
}

type SessionLifecycleCloseActions interface {
	Close(context.Context, string, bool) (session.Session, error)
	CloseAudited(context.Context, session.Session) (session.Session, error)
	ClosePinned(context.Context, string, bool, int, time.Time) (session.Session, error)
}

// SessionCloseEvidence is the closeability already projected by the Session list.
type SessionCloseEvidence struct {
	Closeability   contract.Closeability
	RootAssignment string
}

// SessionLifecycleRuntime binds the module to existing inventories, terminal
// actions and the work ledger after the server and broker are constructed.
type SessionLifecycleRuntime struct {
	Store                        *store.Store
	Broker                       SessionLifecycleBroker
	Reading                      func(context.Context) session.Inventory
	FreshReading                 func(context.Context) session.Inventory
	RecentReading                func(context.Context, time.Duration) session.Inventory
	CloseEvidence                func(context.Context, session.Inventory, string) (SessionCloseEvidence, bool)
	Actions                      func() SessionLifecycleActions
	CloseActions                 func(string) SessionLifecycleCloseActions
	RecordAuditedRootClosure     func(context.Context, WorkCloseAudit, session.Session, string) error
	RecordRootClosure            func(context.Context, string, session.Session, string, bool) error
	AddUnacknowledgedCompletions func(context.Context, map[string]any, string)
	RootCloseReport              func(context.Context, orchestrator.RootAssignment, session.Session, int64, bool) (WorkRootCloseReport, time.Time, string)
	ChildCloseProof              func(context.Context, orchestrator.Record, session.Session, store.Event) string
	RefreshWorkViewer            func(context.Context, session.Session)
	WorkAutoCloseViewer          func(context.Context, session.Session) string
	WorkViewerChanged            func()
	OpenDeliveredTodos           func(context.Context, string) ([]work.DirectTodoV2, bool, error)
	AgentPath                    func(session.Session, string) (string, bool)
	AgentTranscriptPage          func(string, session.Session, string, int, int64) contract.TranscriptPage
	TranscriptEntry              func(transcript.Entry, time.Time) contract.TranscriptEntry
	MachineID                    func() string
	LiveOf                       func(session.Session) ownrecords.Live
}

func WithSessionLifecycleService(svc SessionLifecycleService) Option {
	return func(s *Server) { s.lifecycle = svc }
}

func (s *Server) SessionLifecycleRuntime() SessionLifecycleRuntime {
	rt := SessionLifecycleRuntime{
		Store: s.store, Reading: s.reading, FreshReading: s.freshReading,
		CloseEvidence:            s.sessionCloseEvidence,
		Actions:                  func() SessionLifecycleActions { return s.actions() },
		CloseActions:             func(actor string) SessionLifecycleCloseActions { return s.closeActionsAs(actor) },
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
			if svc := sessionService(s); svc != nil {
				return svc.AgentTranscriptPage(id, item, path, limit, before)
			}
			return contract.TranscriptPage{ID: id, Evidence: contract.EvidenceNone, Entries: []contract.TranscriptEntry{}}
		},
		MachineID: s.cloudExecutionMachine, LiveOf: liveOf,
	}
	if s.broker != nil {
		rt.Broker = s.broker
	}
	if s.readings != nil {
		rt.RecentReading = s.readings.ScannedWithin
	}
	return rt
}

func (s *Server) sessionCloseEvidence(ctx context.Context, inv session.Inventory, terminal string) (SessionCloseEvidence, bool) {
	rows := s.sessionsPayloadFrom(ctx, inv).Sessions
	for i := range rows {
		row := &rows[i]
		if row.ID == terminal {
			evidence := SessionCloseEvidence{Closeability: row.Closeability}
			if row.RootAssignment != nil {
				evidence.RootAssignment = row.RootAssignment.ID
			}
			return evidence, true
		}
	}
	return SessionCloseEvidence{}, false
}

// SessionLifecycleHeavyPlace is a callback's declared work and compile-slot phase.
type SessionLifecycleHeavyPlace struct{ reason, phase string }

func NewSessionLifecycleHeavyPlace(reason, phase string) SessionLifecycleHeavyPlace {
	return SessionLifecycleHeavyPlace{reason: reason, phase: phase}
}

func (p SessionLifecycleHeavyPlace) Reason() string { return p.reason }
func (p SessionLifecycleHeavyPlace) Phase() string  { return p.phase }

type HeavySlotPlace = SessionLifecycleHeavyPlace
type heavySlotPlace = SessionLifecycleHeavyPlace
