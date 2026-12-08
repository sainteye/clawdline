package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
)

// Bindings for the feature's remaining collaborators are callbacks rather than
// a dependency on the Server or its lifecycle.
func sessionCoreRuntimeFor(s *Server) daemonports.SessionCoreRuntime {
	runtime := daemonports.SessionCoreRuntime{
		SessionLaunchRuntime: daemonports.SessionLaunchRuntime{
			OwnedStart: antigravityService(s),
			ListProjectPlaces: func(live []string, limit int) []projects.Place {
				return listProjectPlaces(s, live, limit)
			},
			RegisteredPlaceForStart: func(id string) (projects.Place, bool) {
				return registeredPlaceForStart(s, id)
			},
			ResolveSquadSnapshot: func(ctx context.Context, personaID string, projectPath string) (json.RawMessage, error) {
				return resolveSquadSnapshot(s, ctx, personaID, projectPath)
			},
			MemoryLaunchText: func(dir string) string {
				return memoryLaunchText(s, dir)
			},
			PrepareWorkflow: func(ctx context.Context, root string, resume string, parent string) (workflowlaunch.Prepared, error) {
				return prepareWorkflow(s, ctx, root, resume, parent)
			},
			BoardTitles: func(ctx context.Context, projectPath string, assistant string, conversations []string, known []model.RootAssignment) (map[string]ownrecords.BoardTitle, error) {
				return boardTitles(s, ctx, projectPath, assistant, conversations, known)
			},
			StartCoordinator: func(w http.ResponseWriter, r *http.Request, assistant string) {
				startCoordinator(s, w, r, assistant)
			},
			ResumeOwnedAssistant: func(w http.ResponseWriter, r *http.Request, id string, conversation string, persona string, assistant string) {
				resumeOwnedAssistant(s, w, r, id, conversation, persona, assistant)
			},
			PastOwnedAssistant: func(w http.ResponseWriter, r *http.Request, ctx context.Context, place projects.Place, limit int, assistant string) {
				pastOwnedAssistant(s, w, r, ctx, place, limit, assistant)
			},
			ScheduledConversation: func(ctx context.Context, dir string, assistant string, conversation string) bool {
				return scheduledConversation(s, ctx, dir, assistant, conversation)
			},
			HoldLaunch: func(id string) {
				if s.lifecycle != nil {
					s.lifecycle.NoteLaunch(id)
				}
			},
		},
		SessionMeasureRuntime: sessionMeasureRuntime(s),
		ProjectIcons: func() *icon.Registry {
			return ProjectIcons(s)
		},
		Owed: func(ctx context.Context, sessions []session.Session) ([]task.Obligation, error) {
			return owed(s, ctx, sessions)
		},
		TaskPage: func(ctx context.Context) (contract.TaskList, error) { return tasksPayload(s, ctx, 0, 50) },
		ObserveExecutions: func(ctx context.Context, inv session.Inventory, items []session.Session, lives []ownrecords.Live) map[string]string {
			return observeExecutions(s, ctx, inv, items, lives)
		},
		ProjectHeavyWork: func(ctx context.Context, tasks []brokerstate.Record, unreadable []outboxsvc.Unreadable, err error) daemonports.SessionHeavyWork {
			return projectSessionHeavyWork(s, ctx, tasks, unreadable, err)
		},
		OwnOverlayOf: func(ctx context.Context, lives []ownrecords.Live, tasks []brokerstate.Record, unreadable []outboxsvc.Unreadable, readErr error) (ownrecords.Own, error) {
			return ownOverlayOf(s, ctx, lives, tasks, unreadable, readErr)
		},
		WithOwnSessionTitles: func(base ownrecords.Snapshot, now time.Time) ownrecords.Snapshot {
			return withOwnSessionTitles(s, base, now)
		},
		LookupDispatchBot: func(ctx context.Context, key projectassistant.BotKey) (projectassistant.Bot, error) {
			return lookupDispatchBot(s, ctx, key)
		},
		CachedProjectKey: func(cwd string) (string, bool) {
			return cachedProjectKey(s, cwd)
		},
		OwnCrown: orchestratorHooks(s).OwnCrown,
		Recap: func(item session.Session) *contract.SessionRecap {
			if !SessionRecapsOn(s) {
				return nil
			}
			return sessionFeaturesHooks(s).RecapFor(item)
		},
		OwnedContextUsage: func(item session.Session) (int64, int64, bool) {
			if host := ownedHost(s, item.Assistant); host != nil {
				usage, ok := host.ContextUsage(item)
				return usage.Used, usage.Size, ok
			}
			return 0, 0, false
		},
		Antigravity: func() (ports.AntigravityBindings, func(context.Context, ports.AntigravityBinding) error) {
			if ag := antigravityService(s); ag != nil {
				return ag.Bindings(), ag.CheckActionPolicy
			}
			return nil, nil
		},
		PrepareSend: func(ctx context.Context, id string, expected string, text string) (string, func(error), error) {
			return prepareCodegraphSend(s, ctx, id, expected, text)
		},
		PersonWrote: func(ctx context.Context, r *http.Request, sent session.Session, text string) {
			personWrote(s, ctx, r, sent, text)
		},
		ConfigureCodegraphGuidance: func(ctx context.Context, w http.ResponseWriter, r *http.Request, id string, raw []byte) {
			configureCodegraphGuidance(s, ctx, w, r, id, raw)
		},
		TitleRoute: sessionFeaturesHooks(s).TitleRoute,
		SessionDisplayLabel: func(ctx context.Context, item session.Session) string {
			return sessionDisplayLabel(s, ctx, item)
		},
		CloseActions: func(r *http.Request) app.Actions {
			return closeActions(s, r)
		},
		RecordRootClosure: func(ctx context.Context, assignment string, closed session.Session, method string, forced bool) error {
			return recordRootClosure(s, ctx, assignment, closed, method, forced)
		},
	}
	if s.broker != nil {
		runtime.SessionTasks = s.broker.SessionTasks
		runtime.OwedOf = s.broker.OwedOf
		runtime.SessionLanguage = s.broker.SessionLanguage
	}
	return runtime
}

func sessionMeasureRuntime(s *Server) daemonports.SessionMeasureRuntime {
	r := daemonports.SessionMeasureRuntime{
		LaunchHoldCount: func() int {
			if s.lifecycle != nil {
				return s.lifecycle.LaunchHoldCount()
			}
			return 0
		},
		SecretUsage: configOpsHooks(s).SecretUsage,
		ScheduledClosesReading: func() capacity.Reading {
			return scheduledClosesReading(s)
		},
		WorkViewerReading: func() capacity.Reading {
			return workViewerReading(s)
		},
		ExecutionMachine: func() string {
			return executionMachine(s)
		},
		HumanInterventionCapacityReading: func(open bool) capacity.Reading {
			return humanInterventionCapacityReading(s, open)
		},
	}
	if s.agents != nil {
		r.AgentRows = s.agents.RowsReading
	}
	return r
}

func projectSessionHeavyWork(s *Server, ctx context.Context, tasks []brokerstate.Record, unreadable []outboxsvc.Unreadable, err error) daemonports.SessionHeavyWork {
	conversation, work, places := runningHeavyCallback(s, ctx)
	callbacks, known := map[string][]contract.SessionShell{}, true
	if s.broker != nil {
		callbacks, known = callbackShells(s, tasks, unreadable, err, places)
	}
	return daemonports.SessionHeavyWork{
		Conversation: conversation, Work: work, Callbacks: callbacks, CallbacksKnown: known,
		WaitTargets: func(ctx context.Context, tasks []*ownrecords.Task, labels map[string]string) ([]contract.SessionWaitTarget, int64) {
			return waitTargets(s, ctx, tasks, labels, places)
		},
	}
}

func handleSessionExtension(s *Server, w http.ResponseWriter, r *http.Request) bool {
	if s.lifecycle != nil && s.lifecycle.HandleSessionRoute(w, r) {
		return true
	}
	if svc := projectsOps(s); svc != nil && svc.HandleSessionRoute(w, r) {
		return true
	}
	if id, ok := daemonports.SessionVerbIs(r, "todos", http.MethodGet); ok {
		sessionTodosRead(s, w, r, id)
		return true
	}
	if skills := configOpsHooks(s).SessionSkills; skills != nil {
		if id, ok := daemonports.SessionVerbIs(r, "skills", http.MethodGet); ok {
			skills(w, r, id)
			return true
		}
	}
	return false
}

func resolveSquadSnapshot(s *Server, ctx context.Context, personaID, projectPath string) (json.RawMessage, error) {
	if squad := squadRuntime(s); squad != nil {
		return squad.ResolveSnapshot(ctx, personaID, projectPath)
	}
	return nil, errSquadUnavailable
}
