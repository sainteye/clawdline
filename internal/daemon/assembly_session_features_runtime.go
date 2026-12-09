package daemon

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/coordinator"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func (a *sessionLifecycleAssembly) featuresRuntime() daemonports.SessionFeaturesRuntime {
	providers := a.host.sessionProviders()
	rt := daemonports.SessionFeaturesRuntime{
		Store: a.host.storeHandle(),
		OwnedHost: func(assistant session.Assistant) daemonports.SessionNamingHost {
			if host := a.integrations.ownedHost(assistant); host != nil {
				return host
			}
			return nil
		},
		RecordPath: a.sessions.recordPath,
		OwnOverlay: a.orchestrator.ownOverlay,
		Find:       a.sessions.find,
		RecheckPinnedTarget: func(w http.ResponseWriter, r *http.Request, id string) bool {
			if lc := a.host.lifecycleSvc(); lc != nil {
				return lc.RecheckPinnedTarget(w, r, id)
			}
			return a.admitPinnedTarget(w, r, id)
		},
		NotificationEnabled: a.configCloud.notificationEnabled,
		PromptChanged:       a.promptChanged,
		ReadingWithin:       a.readingWithin,
		FreshReading:        providers.FreshReading,
		SessionList:         func() daemonports.SessionFeatureList { return projectSessionFeatureList(a.sessions.lists().snapshot()) },
		PublishedList: func() daemonports.SessionFeatureList {
			list, _ := a.sessions.lists().sessions.peek()
			return projectSessionFeatureList(list)
		},
		FreshList: func(since time.Time) (daemonports.SessionFeatureList, error) {
			list, err := a.sessions.lists().sessions.since(since)
			return projectSessionFeatureList(list), err
		},
		HasProject: func(ctx context.Context, key string) bool {
			return a.ext != nil && a.ext.work.HasProject != nil && a.ext.work.HasProject(ctx, key)
		},
		BoundCoordinator: a.isBoundCoordinator,
		IntentPlaces: func(ctx context.Context) []projects.Place {
			return a.projects.listProjectPlaces(a.projects.liveDirectories(ctx), 40)
		},
		AvailableAssistants: a.projects.availableAssistants,
	}
	if broker := a.host.brokerHandle(); broker != nil {
		rt.Broker = broker
	}
	if icons := a.projects.icons(); icons != nil {
		rt.ProjectLabel = icons.Label
	}
	return rt
}

func projectSessionFeatureList(snapshot daemonports.SessionsSnapshot) daemonports.SessionFeatureList {
	return daemonports.SessionFeatureList{
		Count: len(snapshot.Sessions), Complete: snapshot.Scan.Complete, CloudComplete: daemonports.CloudListComplete(snapshot.Scan),
		Rows: func(yield func(daemonports.SessionFeatureListRow) bool) {
			for _, row := range snapshot.Sessions {
				if !yield(daemonports.SessionFeatureListRow{TerminalID: row.ID, ConversationID: row.SessionID,
					Assistant: row.Assistant, Label: row.Label, Identity: row.Identity,
					Current: row.Source != nil && row.Source.Freshness == contract.SourceFreshnessCurrent}) {
					return
				}
			}
		},
	}
}

func (a *sessionLifecycleAssembly) isBoundCoordinator(ctx context.Context, conversation string) bool {
	if conversation == "" {
		return false
	}
	c := a.orchestrator.machineCoordinator()
	c.Read = a.host.sessionProviders().FreshReading
	st, err := c.State(ctx)
	return err == nil && st.Record != nil && st.Liveness == coordinator.Online && st.Record.ConversationID == conversation
}

func (a *sessionLifecycleAssembly) promptChanged(id string) {
	a.host.httpServer().PublishScreen(id, "prompt-suggestion")
	if screens := a.sessions.screens(); screens != nil {
		screens.PromptChanged()
	}
}

func (a *sessionLifecycleAssembly) readingWithin(ctx context.Context, age time.Duration) session.Inventory {
	providers := a.host.sessionProviders()
	if providers.ReadingSource() == nil {
		return providers.Inventory().Read(ctx)
	}
	return providers.ReadingSource().Within(ctx, age)
}
