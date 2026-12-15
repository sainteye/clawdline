package daemonports

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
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
	CloseBotRoot(context.Context, model.RootAssignment) error
	CancelBotRoot(context.Context, model.RootAssignment, string) error
	CloseBotChild(context.Context, brokerstate.Record) error
	RunScheduledCloses(context.Context, time.Duration)
	RecordCloseEvent(context.Context, string, string, map[string]any)
	ScheduledClosesReading() capacity.Reading
	StopHeavyCallbacks(context.Context, session.Session, string)
	RunningHeavyCallback(context.Context) (string, *contract.SessionHeavyWork, map[string]SessionLifecycleHeavyPlace)
	CallbackShells([]brokerstate.Record, []outboxsvc.Unreadable, error, map[string]SessionLifecycleHeavyPlace) (map[string][]contract.SessionShell, bool)
	NoteLaunch(string)
	LaunchHoldCount() int
	ExecutionMachine() string
	ExecutionMemoReading() (int, int64)
	ObserveExecutions(context.Context, session.Inventory, []session.Session, []ownrecords.Live) map[string]string
	AdmitExecutionTarget(context.Context, string, string, string) error
	AdmitPinnedSessionRequest(http.ResponseWriter, *http.Request) bool
	AdmitPinnedTarget(http.ResponseWriter, *http.Request, string) bool
	RecheckPinnedTarget(http.ResponseWriter, *http.Request, string) bool
}

type SessionLifecycleActions interface {
	Find(context.Context, string) (session.Session, error)
	FindForRead(context.Context, string) (session.Session, error)
	FreshReading(context.Context) session.Inventory
}

type SessionLifecycleCloseActions interface {
	CancelAudited(context.Context, session.Session) (session.Session, error)
	Close(context.Context, string, bool) (session.Session, error)
	CloseAudited(context.Context, session.Session) (session.Session, error)
	ClosePinned(context.Context, string, bool, int, time.Time) (session.Session, error)
}

// SessionCloseEvidence is the closeability already projected by the Session list.
type SessionCloseEvidence struct {
	Closeability   contract.Closeability
	RootAssignment string
}

// SessionLifecycleLedger is the narrow ledger surface used by session lifecycle routes.
type SessionLifecycleLedger interface {
	Record(context.Context, string) (brokerstate.Record, string, error)
	Records(context.Context) ([]brokerstate.Record, []outboxsvc.Unreadable, error)
	Authenticate(context.Context, string, string) (brokerstate.Record, string, error)
	LiveTasks(context.Context) ([]brokerstate.Record, error)
	RootCloseJournal() botsvc.RootCloseJournal
	RootSweepJournal() botsvc.RootSweepJournal
	Now() time.Time
}

// SessionLifecycleCoordination is the narrow lease and root-assignment surface used by session lifecycle.
type SessionLifecycleCoordination interface {
	Leases(context.Context) ([]brokerstate.LeaseView, error)
	RootAssignmentByID(context.Context, string) (model.RootAssignment, error)
}

// SessionLifecycleDispatch is the narrow task cancellation and callback output surface used by session lifecycle.
type SessionLifecycleDispatch interface {
	CancelTask(context.Context, string, string, string, dispatchsvc.CancelCaller) (dispatchsvc.Cancelled, error)
	ReadCallbackOutput(context.Context, string, string) (brokerstate.Record, dispatchsvc.CallbackOutput, error)
}

// SessionLifecycleMaintenance is the narrow inventory surface used by session lifecycle.
type SessionLifecycleMaintenance interface {
	ReadInventory(context.Context, string, []string) (outboxsvc.Inventory, error)
}

// SessionLifecycleClose is the narrow close and delivery surface used by session lifecycle.
type SessionLifecycleClose interface {
	AmendWorkerClose(context.Context, string, string, session.ReportClose, int64) error
	ProveWorkAutoCloseRoot(context.Context, model.RootAssignment, session.Session, string, string, string) string
	ReportSessionDeliveryWithReport(context.Context, string, string, string, contract.BrokerSessionDeliveryLanding, session.ReportClose, []session.ReportFile) (orchestrator.SessionDelivery, error)
	RequestBotChildClose(context.Context, brokerstate.Record) error
}

// SessionLifecycleBroker scopes session lifecycle to the exact broker sub-services it uses.
type SessionLifecycleBroker struct {
	Ledger       SessionLifecycleLedger
	Coordination SessionLifecycleCoordination
	Dispatch     SessionLifecycleDispatch
	Maintenance  SessionLifecycleMaintenance
	Close        SessionLifecycleClose
}

// NewSessionLifecycleBroker binds the narrow session-lifecycle ports from a live Broker.
func NewSessionLifecycleBroker(b *orchestrator.Broker) *SessionLifecycleBroker {
	if b == nil {
		return nil
	}
	return &SessionLifecycleBroker{
		Ledger:       b.Ledger,
		Coordination: b.Coordination,
		Dispatch:     b.Dispatch,
		Maintenance:  b.Maintenance,
		Close:        b,
	}
}

// SessionLifecycleRuntime binds the module to existing inventories, terminal
// actions and the work ledger after the server and broker are constructed.
type SessionLifecycleRuntime struct {
	Store                        *store.Store
	Broker                       *SessionLifecycleBroker
	Reading                      func(context.Context) session.Inventory
	FreshReading                 func(context.Context) session.Inventory
	RecentReading                func(context.Context, time.Duration) session.Inventory
	CloseEvidence                func(context.Context, session.Inventory, string) (SessionCloseEvidence, bool)
	Actions                      func() SessionLifecycleActions
	CloseActions                 func(string) SessionLifecycleCloseActions
	RecordAuditedRootClosure     func(context.Context, WorkCloseAudit, session.Session, string) error
	RecordRootClosure            func(context.Context, string, session.Session, string, bool) error
	AddUnacknowledgedCompletions func(context.Context, map[string]any, string)
	RootCloseReport              func(context.Context, model.RootAssignment, session.Session, int64, bool) (WorkRootCloseReport, time.Time, string)
	ChildCloseProof              func(context.Context, brokerstate.Record, session.Session, ledger.Event) string
	RefreshWorkViewer            func(context.Context, session.Session)
	WorkAutoCloseViewer          func(context.Context, session.Session) string
	WorkViewerChanged            func()
	OpenDeliveredTodos           func(context.Context, string) ([]work.DirectTodoV2, bool, error)
	AgentPath                    func(session.Session, string) (string, bool)
	AgentTranscriptPage          func(string, session.Session, string, int, int64) contract.TranscriptPage
	MachineID                    func() string
	LiveOf                       func(session.Session) ownrecords.Live
}

// SessionLifecycleHeavyPlace is a callback's declared work and compile-slot phase.
type SessionLifecycleHeavyPlace struct{ reason, phase string }

func NewSessionLifecycleHeavyPlace(reason, phase string) SessionLifecycleHeavyPlace {
	return SessionLifecycleHeavyPlace{reason: reason, phase: phase}
}

func (p SessionLifecycleHeavyPlace) Reason() string { return p.reason }

func (p SessionLifecycleHeavyPlace) Phase() string { return p.phase }

type HeavySlotPlace = SessionLifecycleHeavyPlace
