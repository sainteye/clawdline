package daemonports

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/coordinator"
	"github.com/sainteye/clawdline/internal/domain/icon"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// SessionProviders shares one inventory and observation cache across Session,
// broker and Cloud callers.
type SessionProviders struct {
	inventory     app.Inventory
	readings      *app.InventoryReading
	remoteControl ClaudeRemotePort
}

func (p *SessionProviders) Inventory() *app.Inventory { return &p.inventory }

// ConfigureInventory gives all Session consumers one shared scan source.
func (p *SessionProviders) ConfigureInventory(inv app.Inventory) {
	p.inventory = inv
	p.readings = app.NewInventoryReading(func(ctx context.Context) session.Inventory { return p.inventory.Read(ctx) }, 0)
	p.readings.SetRetentionAge(httptransport.CapacityLimit(capacity.CacheSessionInventory))
	p.readings.SetAnswerAge(httptransport.CapacityLimit(capacity.CacheSourceAnswer))
}

func (p *SessionProviders) ReadingSource() *app.InventoryReading { return p.readings }

func (p *SessionProviders) RemoteControl() ClaudeRemotePort { return p.remoteControl }

func (p *SessionProviders) TerminalHosts() []ports.TerminalHost {
	if p == nil {
		return nil
	}
	return p.inventory.Terminals
}

// Reading returns the shared display inventory, honoring a minimum scan start.
func (p *SessionProviders) Reading(ctx context.Context) session.Inventory {
	if p == nil {
		return session.Inventory{}
	}
	if p.readings == nil {
		return p.inventory.Read(ctx)
	}
	if at, ok := app.ReadingSince(ctx); ok {
		return p.readings.Since(ctx, at)
	}
	return p.readings.Fast(ctx)
}

// FreshReading takes an inventory for a caller about to make a decision.
func (p *SessionProviders) FreshReading(ctx context.Context) session.Inventory {
	if p == nil {
		return session.Inventory{}
	}
	if p.readings == nil {
		return p.inventory.Read(ctx)
	}
	return p.readings.Fresh(ctx)
}

var ErrSessionsUnavailable = errors.New("Session list service is not configured")

type SessionOwnedStart interface {
	OwnedModel(app.Starter, string, string) string
	OpenOwnedAssistant(context.Context, app.Starter, projects.Place, string, string, []string, string) (session.Session, error)
	OwnedStartRefusal(string, error) app.StartRefusal
}

type SessionLaunchRuntime struct {
	OwnedStart              SessionOwnedStart
	ListProjectPlaces       func([]string, int) []projects.Place
	RegisteredPlaceForStart func(string) (projects.Place, bool)
	ResolveSquadSnapshot    func(context.Context, string, string) (json.RawMessage, error)
	MemoryLaunchText        func(string) string
	PrepareWorkflow         func(context.Context, string, string, string) (workflowlaunch.Prepared, error)
	BoardTitles             func(context.Context, string, string, []string, []orchestrator.RootAssignment) (map[string]ownrecords.BoardTitle, error)
	StartCoordinator        func(http.ResponseWriter, *http.Request, string)
	ResumeOwnedAssistant    func(http.ResponseWriter, *http.Request, string, string, string, string)
	PastOwnedAssistant      func(http.ResponseWriter, *http.Request, context.Context, projects.Place, int, string)
	ScheduledConversation   func(context.Context, string, string, string) bool
	HoldLaunch              func(string)
}

type SessionMeasureRuntime struct {
	AgentRows                        func() capacity.Reading
	PromptSuggestionUsage            func() (int, int)
	RecapUsage                       func(bool) int
	LaunchHoldCount                  func() int
	SecretUsage                      func() (int64, int64)
	WaitTargetsReading               func() capacity.Reading
	ScheduledClosesReading           func() capacity.Reading
	WorkViewerReading                func() capacity.Reading
	TitleReading                     func(bool) capacity.Reading
	ExecutionMachine                 func() string
	HumanInterventionCapacityReading func(bool) capacity.Reading
}

type SessionHeavyWork struct {
	Conversation   string
	Work           *contract.SessionHeavyWork
	Callbacks      map[string][]contract.SessionShell
	CallbacksKnown bool
	WaitTargets    func(context.Context, []*ownrecords.Task, map[string]string) ([]contract.SessionWaitTarget, int64)
}

type SessionCoreRuntime struct {
	SessionTasks    func(context.Context, []string) ([]orchestrator.Record, []orchestrator.Unreadable, error)
	OwedOf          func([]orchestrator.Record, []orchestrator.Unreadable, []session.Session) ([]task.Obligation, error)
	SessionLanguage func(string) string
	SessionLaunchRuntime
	SessionMeasureRuntime
	ProjectIcons               func() *icon.Registry
	Owed                       func(context.Context, []session.Session) ([]task.Obligation, error)
	TaskPage                   func(context.Context) (contract.TaskList, error)
	ObserveExecutions          func(context.Context, session.Inventory, []session.Session, []ownrecords.Live) map[string]string
	ProjectHeavyWork           func(context.Context, []orchestrator.Record, []orchestrator.Unreadable, error) SessionHeavyWork
	OwnOverlayOf               func(context.Context, []ownrecords.Live, []orchestrator.Record, []orchestrator.Unreadable, error) (ownrecords.Own, error)
	WithOwnSessionTitles       func(ownrecords.Snapshot, time.Time) ownrecords.Snapshot
	LookupDispatchBot          func(context.Context, pa.BotKey) (pa.Bot, error)
	CachedProjectKey           func(string) (string, bool)
	OwnCrown                   func(*coordinator.Record, ownrecords.Live) *contract.SessionCoordinator
	Recap                      func(session.Session) *contract.SessionRecap
	OwnedContextUsage          func(session.Session) (used, size int64, ok bool)
	Antigravity                func() (ports.AntigravityBindings, func(context.Context, ports.AntigravityBinding) error)
	PrepareSend                func(context.Context, string, string, string) (string, func(error), error)
	PersonWrote                func(context.Context, *http.Request, session.Session, string)
	ConfigureCodegraphGuidance func(context.Context, http.ResponseWriter, *http.Request, string, []byte)
	TitleRoute                 func(context.Context, http.ResponseWriter, *http.Request, string, string)
	SessionDisplayLabel        func(context.Context, session.Session) string
	CloseActions               func(*http.Request) app.Actions
	RecordRootClosure          func(context.Context, string, session.Session, string, bool) error
}

// SessionCore connects cross-feature operations to the Sessions module.
type SessionCore interface {
	Providers() *SessionProviders
	UseProviders(*SessionProviders)
	ScreenSessions(context.Context) []ownrecords.OnScreen
	ServeSessions(http.ResponseWriter, *http.Request)
	ServePlace(http.ResponseWriter, *http.Request)
	SnapshotFrom(context.Context, session.Inventory) SessionsSnapshot
	Products() SessionProducts
	CloudSessions(context.Context) ([]byte, bool)
	CloudSessionsFresh(context.Context) ([]byte, bool)
	CloudSessionLook(string)
	Actions() app.Actions
	CloseEvidence(http.ResponseWriter, context.Context, string, string, bool) (SessionClosePin, bool)
	PrepareStarter(session.Inventory) func(string) app.Starter
	WarmShells() *terminal.WarmShells
	OsascriptDiagnostics() *contract.OsascriptDiagnostics
}

const SessionDeliveredEvent = eventSessionDelivered

func (p *SessionProviders) SetRemoteControl(port ClaudeRemotePort) { p.remoteControl = port }
