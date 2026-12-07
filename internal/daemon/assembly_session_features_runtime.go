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

// SessionFeaturesRuntimeFor connects feature code to the existing shared producers.
func SessionFeaturesRuntimeFor(s *Server) daemonports.SessionFeaturesRuntime {
	rt := daemonports.SessionFeaturesRuntime{
		Store: s.store,
		OwnedHost: func(assistant session.Assistant) daemonports.SessionNamingHost {
			if host := s.ownedHost(assistant); host != nil {
				return host
			}
			return nil
		},
		RecordPath: s.recordPath,
		OwnOverlay: s.ownOverlay,
		Find: func(ctx context.Context, id string) (session.Session, error) {
			return s.actions().Find(ctx, id)
		},
		RecheckPinnedTarget: func(w http.ResponseWriter, r *http.Request, id string) bool {
			if s.lifecycle != nil {
				return s.lifecycle.RecheckPinnedTarget(w, r, id)
			}
			return s.admitPinnedTarget(w, r, id)
		},
		NotificationEnabled: s.notificationEnabled,
		PromptChanged:       s.sessionPromptChanged,
		ReadingWithin:       s.readingWithin,
		FreshReading:        s.freshReading,
		SessionList:         func() daemonports.SessionFeatureList { return projectSessionFeatureList(s.lists().snapshot()) },
		PublishedList: func() daemonports.SessionFeatureList {
			list, _ := s.lists().sessions.peek()
			return projectSessionFeatureList(list)
		},
		FreshList: func(since time.Time) (daemonports.SessionFeatureList, error) {
			list, err := s.lists().sessions.since(since)
			return projectSessionFeatureList(list), err
		},
		HasProject: func(ctx context.Context, key string) bool {
			has := s.workHooks().HasProject
			return has != nil && has(ctx, key)
		},
		BoundCoordinator: s.isBoundCoordinator,
		IntentPlaces: func(ctx context.Context) []projects.Place {
			return s.listProjectPlaces(s.liveDirectories(ctx), 40)
		},
		AvailableAssistants: s.availableAssistants,
	}
	if s.broker != nil {
		rt.Broker = s.broker
	}
	if icons := s.ProjectIcons(); icons != nil {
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

func (part *sessionAssembly) isBoundCoordinator(ctx context.Context, conversation string) bool {
	s := part.server
	if conversation == "" {
		return false
	}
	c := s.coordinator()
	c.Read = s.freshReading
	st, err := c.State(ctx)
	return err == nil && st.Record != nil && st.Liveness == coordinator.Online && st.Record.ConversationID == conversation
}

func (part *sessionAssembly) sessionPromptChanged(id string) {
	s := part.server
	s.PublishScreen(id, "prompt-suggestion")
	if screens := s.sessionScreens(); screens != nil {
		screens.PromptChanged()
	}
}

// ObserveSessionRecaps attaches the book to the shared inventory producer.
func (part *sessionAssembly) ObserveSessionRecaps(observe func(context.Context, session.Inventory)) {
	s := part.server
	if s.ReadingSource() != nil {
		s.ReadingSource().Observe(observe)
	}
}

func (part *sessionAssembly) readingWithin(ctx context.Context, age time.Duration) session.Inventory {
	s := part.server
	if s.ReadingSource() == nil {
		return s.Inventory().Read(ctx)
	}
	return s.ReadingSource().Within(ctx, age)
}
