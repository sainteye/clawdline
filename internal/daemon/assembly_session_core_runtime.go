package daemon

import (
	"context"
	"errors"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Bindings for the feature's remaining collaborators are callbacks rather than
// a dependency on the Server or its lifecycle.
func (a *sessionAssembly) coreRuntime() daemonports.SessionCoreRuntime {
	runtime := daemonports.SessionCoreRuntime{
		SessionLaunchRuntime: daemonports.SessionLaunchRuntime{
			ListProjectPlaces:       a.projects.listProjectPlaces,
			RegisteredPlaceForStart: a.projects.registeredPlaceForStart,
			ResolveSquadSnapshot:    a.integrations.resolveSquadSnapshot,
			MemoryLaunchText:        a.projects.memoryLaunchText,
			PrepareWorkflow:         a.orchestrator.prepareWorkflow,
			BoardTitles: func(ctx context.Context, projectPath, assistant string, conversations []string, known []model.RootAssignment) (map[string]ownrecords.BoardTitle, error) {
				if a.ext != nil && a.ext.work.BoardTitles != nil {
					return a.ext.work.BoardTitles(ctx, projectPath, assistant, conversations, known)
				}
				return nil, nil
			},
			StartCoordinator: func(w http.ResponseWriter, r *http.Request, assistant string) {
				if a.ext != nil && a.ext.orchestrator.StartCoordinator != nil {
					a.ext.orchestrator.StartCoordinator(w, r, assistant)
					return
				}
				httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The machine coordinator is unavailable.")
			},
			ResumeOwnedAssistant:  a.integrations.resumeOwnedAssistant,
			PastOwnedAssistant:    a.integrations.pastOwnedAssistant,
			ScheduledConversation: a.configCloud.scheduledConversation,
			HoldLaunch: func(id string) {
				if lc := a.host.lifecycleSvc(); lc != nil {
					lc.NoteLaunch(id)
				}
			},
		},
		SessionMeasureRuntime: a.measureRuntime(),
		ProjectIcons:          a.projects.icons,
		Owed:                  a.orchestrator.owed,
		TaskPage: func(ctx context.Context) (contract.TaskList, error) {
			if a.ext != nil && a.ext.orchestrator.TaskPage != nil {
				return a.ext.orchestrator.TaskPage(ctx, 0, 50)
			}
			return contract.TaskList{}, errOrchestratorRecordsUnavailable
		},
		ObserveExecutions:    a.lifecycle.observeExecutions,
		ProjectHeavyWork:     a.projectHeavyWork,
		OwnOverlayOf:         a.orchestrator.ownOverlayOf,
		WithOwnSessionTitles: a.lifecycle.withOwnTitles,
		LookupDispatchBot: func(ctx context.Context, key projectassistant.BotKey) (projectassistant.Bot, error) {
			if a.ext != nil && a.ext.projectAssistants != nil {
				return a.ext.projectAssistants.LookupDispatchBot(ctx, key)
			}
			return projectassistant.Bot{}, errors.New("Bot registry unavailable")
		},
		CachedProjectKey: a.projects.cachedProjectKey,
		Recap: func(item session.Session) *contract.SessionRecap {
			if !a.lifecycle.recapsOn() {
				return nil
			}
			return a.ext.sessionFeatures.RecapFor(item)
		},
		OwnedContextUsage: func(item session.Session) (int64, int64, bool) {
			if host := a.integrations.ownedHost(item.Assistant); host != nil {
				usage, ok := host.ContextUsage(item)
				return usage.Used, usage.Size, ok
			}
			return 0, 0, false
		},
		Antigravity: func() (ports.AntigravityBindings, func(context.Context, ports.AntigravityBinding) error) {
			if a.ext != nil && a.ext.antigravity != nil {
				return a.ext.antigravity.Bindings(), a.ext.antigravity.CheckActionPolicy
			}
			return nil, nil
		},
		PrepareSend: func(ctx context.Context, id, expected, text string) (string, func(error), error) {
			if a.ext != nil && a.ext.projectsOps != nil {
				return a.ext.projectsOps.PrepareCodegraphSend(ctx, id, expected, text)
			}
			return "", func(error) {}, nil
		},
		PersonWrote: a.personWrote,
		ConfigureCodegraphGuidance: func(ctx context.Context, w http.ResponseWriter, r *http.Request, id string, raw []byte) {
			if a.ext != nil && a.ext.projectsOps != nil {
				a.ext.projectsOps.ConfigureCodegraphGuidance(ctx, w, r, id, raw)
				return
			}
			httptransport.WriteNoSuchRoute(w, r)
		},
		SessionDisplayLabel: a.lifecycle.displayLabel,
		CloseActions:        a.closeActions,
		RecordRootClosure:   a.recordRootClosure,
	}
	if a.ext != nil {
		runtime.OwnedStart = a.ext.antigravity
		runtime.OwnCrown = a.ext.orchestrator.OwnCrown
		runtime.TitleRoute = a.ext.sessionFeatures.TitleRoute
	}
	if broker := a.host.brokerHandle(); broker != nil {
		runtime.SessionTasks = broker.Ledger.SessionTasks
		runtime.OwedOf = broker.Maintenance.OwedOf
		runtime.SessionLanguage = broker.Host.SessionLanguage
	}
	return runtime
}

func (a *sessionAssembly) measureRuntime() daemonports.SessionMeasureRuntime {
	r := daemonports.SessionMeasureRuntime{
		LaunchHoldCount: func() int {
			if lc := a.host.lifecycleSvc(); lc != nil {
				return lc.LaunchHoldCount()
			}
			return 0
		},
		ScheduledClosesReading: func() capacity.Reading {
			if lc := a.host.lifecycleSvc(); lc != nil {
				return lc.ScheduledClosesReading()
			}
			return capacity.Reading{Known: true, Note: "in memory; a restart drops them"}
		},
		WorkViewerReading: func() capacity.Reading {
			if a.ext != nil && a.ext.work.ViewerReading != nil {
				return a.ext.work.ViewerReading()
			}
			return capacity.Reading{Known: true}
		},
		ExecutionMachine: a.lifecycle.executionMachine,
		HumanInterventionCapacityReading: func(open bool) capacity.Reading {
			if a.ext != nil && a.ext.observability != nil {
				return a.ext.observability.Capacity().HumanInterventionCapacityReading(open)
			}
			return capacity.Unmeasured("the observability service is not configured")
		},
	}
	if a.ext != nil {
		r.SecretUsage = a.ext.configOps.SecretUsage
	}
	if agents := a.host.subagents(); agents != nil {
		r.AgentRows = agents.RowsReading
	}
	return r
}

func (a *sessionAssembly) projectHeavyWork(ctx context.Context, tasks []brokerstate.Record, unreadable []outboxsvc.Unreadable, err error) daemonports.SessionHeavyWork {
	var conversation string
	var work *contract.SessionHeavyWork
	var places map[string]daemonports.HeavySlotPlace
	if lc := a.host.lifecycleSvc(); lc != nil {
		conversation, work, places = lc.RunningHeavyCallback(ctx)
	}
	callbacks, known := map[string][]contract.SessionShell{}, true
	if a.host.brokerHandle() != nil {
		if lc := a.host.lifecycleSvc(); lc != nil {
			callbacks, known = lc.CallbackShells(tasks, unreadable, err, places)
		} else {
			callbacks, known = nil, false
		}
	}
	return daemonports.SessionHeavyWork{
		Conversation: conversation, Work: work, Callbacks: callbacks, CallbacksKnown: known,
		WaitTargets: func(ctx context.Context, tasks []*ownrecords.Task, labels map[string]string) ([]contract.SessionWaitTarget, int64) {
			if a.ext != nil && a.ext.sessionFeatures.WaitTargets != nil {
				return a.ext.sessionFeatures.WaitTargets(ctx, tasks, labels, places)
			}
			return nil, 0
		},
	}
}

func (a *sessionAssembly) handleExtension(w http.ResponseWriter, r *http.Request) bool {
	if lc := a.host.lifecycleSvc(); lc != nil && lc.HandleSessionRoute(w, r) {
		return true
	}
	if a.ext != nil && a.ext.projectsOps != nil && a.ext.projectsOps.HandleSessionRoute(w, r) {
		return true
	}
	if id, ok := daemonports.SessionVerbIs(r, "todos", http.MethodGet); ok {
		if a.ext != nil && a.ext.work.SessionTodosRead != nil {
			a.ext.work.SessionTodosRead(w, r, id)
		} else {
			httptransport.WriteNoSuchRoute(w, r)
		}
		return true
	}
	if a.ext != nil && a.ext.configOps.SessionSkills != nil {
		if id, ok := daemonports.SessionVerbIs(r, "skills", http.MethodGet); ok {
			a.ext.configOps.SessionSkills(w, r, id)
			return true
		}
	}
	return false
}
