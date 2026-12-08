package daemon

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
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
			if host := ownedHost(s, assistant); host != nil {
				return host
			}
			return nil
		},
		RecordPath: func(item session.Session) string {
			return recordPath(s, item)
		},
		OwnOverlay: func(ctx context.Context, lives []ownrecords.Live) (ownrecords.Own, error) {
			return ownOverlay(s, ctx, lives)
		},
		Find: func(ctx context.Context, id string) (session.Session, error) {
			return actions(s).Find(ctx, id)
		},
		RecheckPinnedTarget: func(w http.ResponseWriter, r *http.Request, id string) bool {
			if s.lifecycle != nil {
				return s.lifecycle.RecheckPinnedTarget(w, r, id)
			}
			return admitPinnedTarget(s, w, r, id)
		},
		NotificationEnabled: func(key string) bool {
			return notificationEnabled(s, key)
		},
		PromptChanged: func(id string) {
			sessionPromptChanged(s, id)
		},
		ReadingWithin: func(ctx context.Context, age time.Duration) session.Inventory {
			return readingWithin(s, ctx, age)
		},
		FreshReading: s.freshReading,
		SessionList:  func() daemonports.SessionFeatureList { return projectSessionFeatureList(lists(s).snapshot()) },
		PublishedList: func() daemonports.SessionFeatureList {
			list, _ := lists(s).sessions.peek()
			return projectSessionFeatureList(list)
		},
		FreshList: func(since time.Time) (daemonports.SessionFeatureList, error) {
			list, err := lists(s).sessions.since(since)
			return projectSessionFeatureList(list), err
		},
		HasProject: func(ctx context.Context, key string) bool {
			has := workHooks(s).HasProject
			return has != nil && has(ctx, key)
		},
		BoundCoordinator: func(ctx context.Context, conversation string) bool {
			return isBoundCoordinator(s, ctx, conversation)
		},
		IntentPlaces: func(ctx context.Context) []projects.Place {
			return listProjectPlaces(s, liveDirectories(s, ctx), 40)
		},
		AvailableAssistants: func() []contract.StartAssistant {
			return availableAssistants(s)
		},
	}
	if s.broker != nil {
		rt.Broker = s.broker
	}
	if icons := ProjectIcons(s); icons != nil {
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

func isBoundCoordinator(s *Server, ctx context.Context, conversation string) bool {
	if conversation == "" {
		return false
	}
	c := machineCoordinator(s)
	c.Read = s.freshReading
	st, err := c.State(ctx)
	return err == nil && st.Record != nil && st.Liveness == coordinator.Online && st.Record.ConversationID == conversation
}

func sessionPromptChanged(s *Server, id string) {
	s.PublishScreen(id, "prompt-suggestion")
	if screens := s.sessionScreens(); screens != nil {
		screens.PromptChanged()
	}
}

// ObserveSessionRecaps attaches the book to the shared inventory producer.
func ObserveSessionRecaps(s *Server, observe func(context.Context, session.Inventory)) {
	if s.ReadingSource() != nil {
		s.ReadingSource().Observe(observe)
	}
}

func readingWithin(s *Server, ctx context.Context, age time.Duration) session.Inventory {
	if s.ReadingSource() == nil {
		return s.Inventory().Read(ctx)
	}
	return s.ReadingSource().Within(ctx, age)
}
