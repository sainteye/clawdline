package daemon

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Bindings for the feature's remaining collaborators are callbacks rather than
// a dependency on the Server or its lifecycle.
func sessionCoreRuntimeFor(s *Server) daemonports.SessionCoreRuntime {
	runtime := daemonports.SessionCoreRuntime{
		SessionLaunchRuntime: daemonports.SessionLaunchRuntime{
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

func (part *sessionAssembly) sessionMeasureRuntime() daemonports.SessionMeasureRuntime {
	s := part.server
	r := daemonports.SessionMeasureRuntime{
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

func (part *sessionAssembly) projectSessionHeavyWork(ctx context.Context, tasks []orchestrator.Record, unreadable []orchestrator.Unreadable, err error) daemonports.SessionHeavyWork {
	s := part.server
	conversation, work, places := s.runningHeavyCallback(ctx)
	callbacks, known := map[string][]contract.SessionShell{}, true
	if s.broker != nil {
		callbacks, known = s.callbackShells(tasks, unreadable, err, places)
	}
	return daemonports.SessionHeavyWork{
		Conversation: conversation, Work: work, Callbacks: callbacks, CallbacksKnown: known,
		WaitTargets: func(ctx context.Context, tasks []*ownrecords.Task, labels map[string]string) ([]contract.SessionWaitTarget, int64) {
			return s.waitTargets(ctx, tasks, labels, places)
		},
	}
}

func (part *sessionAssembly) handleSessionExtension(w http.ResponseWriter, r *http.Request) bool {
	s := part.server
	if s.lifecycle != nil && s.lifecycle.HandleSessionRoute(w, r) {
		return true
	}
	if svc := s.projectsOps(); svc != nil && svc.HandleSessionRoute(w, r) {
		return true
	}
	if id, ok := daemonports.SessionVerbIs(r, "todos", http.MethodGet); ok {
		s.sessionTodosRead(w, r, id)
		return true
	}
	if skills := s.configOpsHooks().SessionSkills; skills != nil {
		if id, ok := daemonports.SessionVerbIs(r, "skills", http.MethodGet); ok {
			skills(w, r, id)
			return true
		}
	}
	return false
}

func (part *sessionAssembly) coreSessionSubroute(w http.ResponseWriter, r *http.Request) {
	s := part.server
	if !s.handleSessionExtension(w, r) {
		httptransport.WriteNoSuchRoute(w, r)
	}
}

// Reading is this machine's current session reading.

func (part *sessionAssembly) resolveSquadSnapshot(ctx context.Context, personaID, projectPath string) (json.RawMessage, error) {
	s := part.server
	if squad := s.squadRuntime(); squad != nil {
		return squad.ResolveSnapshot(ctx, personaID, projectPath)
	}
	return nil, errSquadUnavailable
}
