package http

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
)

// SessionProviders is owned by the Sessions module. The transport holds a
// reference while its remaining admission and orchestration code shares the
// same underlying inventory and observation cache.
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
	p.readings.SetRetentionAge(CapacityLimit(capacity.CacheSessionInventory))
	p.readings.SetAnswerAge(CapacityLimit(capacity.CacheSourceAnswer))
}

func (p *SessionProviders) ReadingSource() *app.InventoryReading { return p.readings }
func (p *SessionProviders) RemoteControl() ClaudeRemotePort      { return p.remoteControl }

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

// Bindings for the feature's remaining collaborators are callbacks rather than
// a dependency on the Server or its lifecycle.
func sessionCoreRuntimeFor(s *Server) SessionCoreRuntime {
	runtime := SessionCoreRuntime{
		SessionLaunchRuntime: SessionLaunchRuntime{
			OwnedStart:              s.antigravityService(),
			ListProjectPlaces:       s.listProjectPlaces,
			RegisteredPlaceForStart: s.registeredPlaceForStart,
			ResolveSquadSnapshot:    s.resolveSquadSnapshot,
			MemoryLaunchText:        s.memoryLaunchText,
			PrepareWorkflow:         s.prepareWorkflow,
			BoardTitles:             s.boardTitles,
			StartCoordinator:        s.startCoordinator,
			ResumeOwnedAssistant:    s.resumeOwnedAssistant,
			PastOwnedAssistant:      s.pastOwnedAssistant,
			ScheduledConversation:   s.scheduledConversation,
			HoldLaunch: func(id string) {
				if s.lifecycle != nil {
					s.lifecycle.NoteLaunch(id)
				}
			},
		},
		SessionMeasureRuntime: s.sessionMeasureRuntime(),
		ProjectIcons:          s.ProjectIcons,
		Owed:                  s.owed,
		TaskPage:              func(ctx context.Context) (contract.TaskList, error) { return s.tasksPayload(ctx, 0, 50) },
		ObserveExecutions:     s.observeExecutions,
		ProjectHeavyWork:      s.projectSessionHeavyWork,
		OwnOverlayOf:          s.ownOverlayOf,
		WithOwnSessionTitles:  s.withOwnSessionTitles,
		LookupDispatchBot:     s.lookupDispatchBot,
		CachedProjectKey:      s.cachedProjectKey,
		OwnCrown:              s.orchestratorHooks().OwnCrown,
		Recap: func(item session.Session) *contract.SessionRecap {
			if !s.SessionRecapsOn() {
				return nil
			}
			return s.sessionFeaturesHooks().RecapFor(item)
		},
		OwnedContextUsage: func(item session.Session) (int64, int64, bool) {
			if host := s.ownedHost(item.Assistant); host != nil {
				usage, ok := host.ContextUsage(item)
				return usage.Used, usage.Size, ok
			}
			return 0, 0, false
		},
		Antigravity: func() (ports.AntigravityBindings, func(context.Context, ports.AntigravityBinding) error) {
			if ag := s.antigravityService(); ag != nil {
				return ag.Bindings(), ag.CheckActionPolicy
			}
			return nil, nil
		},
		PrepareSend:                s.prepareCodegraphSend,
		PersonWrote:                s.personWrote,
		ConfigureCodegraphGuidance: s.configureCodegraphGuidance,
		TitleRoute:                 s.sessionFeaturesHooks().TitleRoute,
		SessionDisplayLabel:        s.sessionDisplayLabel,
		CloseActions:               s.closeActions,
		RecordRootClosure:          s.recordRootClosure,
	}
	if s.broker != nil {
		runtime.SessionTasks = s.broker.SessionTasks
		runtime.OwedOf = s.broker.OwedOf
		runtime.SessionLanguage = s.broker.SessionLanguage
	}
	return runtime
}

func (s *Server) sessionMeasureRuntime() SessionMeasureRuntime {
	r := SessionMeasureRuntime{
		LaunchHoldCount: func() int {
			if s.lifecycle != nil {
				return s.lifecycle.LaunchHoldCount()
			}
			return 0
		},
		SecretUsage:                      s.configOpsHooks().SecretUsage,
		ScheduledClosesReading:           s.scheduledClosesReading,
		WorkViewerReading:                s.workViewerReading,
		ExecutionMachine:                 s.executionMachine,
		HumanInterventionCapacityReading: s.humanInterventionCapacityReading,
	}
	if s.agents != nil {
		r.AgentRows = s.agents.RowsReading
	}
	return r
}

func (s *Server) projectSessionHeavyWork(ctx context.Context, tasks []orchestrator.Record, unreadable []orchestrator.Unreadable, err error) SessionHeavyWork {
	conversation, work, places := s.runningHeavyCallback(ctx)
	callbacks, known := map[string][]contract.SessionShell{}, true
	if s.broker != nil {
		callbacks, known = s.callbackShells(tasks, unreadable, err, places)
	}
	return SessionHeavyWork{
		Conversation: conversation, Work: work, Callbacks: callbacks, CallbacksKnown: known,
		WaitTargets: func(ctx context.Context, tasks []*ownrecords.Task, labels map[string]string) ([]contract.SessionWaitTarget, int64) {
			return s.waitTargets(ctx, tasks, labels, places)
		},
	}
}

// SessionCore connects the transport's remaining cross-feature operations to Sessions.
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

func (s *Server) handleSessionExtension(w http.ResponseWriter, r *http.Request) bool {
	if s.lifecycle != nil && s.lifecycle.HandleSessionRoute(w, r) {
		return true
	}
	if svc := s.projectsOps(); svc != nil && svc.HandleSessionRoute(w, r) {
		return true
	}
	if id, ok := sessionVerbIs(r, "todos", http.MethodGet); ok {
		s.sessionTodosRead(w, r, id)
		return true
	}
	if skills := s.configOpsHooks().SessionSkills; skills != nil {
		if id, ok := sessionVerbIs(r, "skills", http.MethodGet); ok {
			skills(w, r, id)
			return true
		}
	}
	return false
}

func (s *Server) coreSessionSubroute(w http.ResponseWriter, r *http.Request) {
	if !s.handleSessionExtension(w, r) {
		writeNoSuchRoute(w, r)
	}
}

// Reading is this machine's current session reading.
func (s *Server) Reading(ctx context.Context) session.Inventory { return s.reading(ctx) }

func (s *Server) resolveSquadSnapshot(ctx context.Context, personaID, projectPath string) (json.RawMessage, error) {
	if squad := s.squadRuntime(); squad != nil {
		return squad.ResolveSnapshot(ctx, personaID, projectPath)
	}
	return nil, errSquadUnavailable
}
