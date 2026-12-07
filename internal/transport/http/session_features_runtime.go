package http

import (
	"context"
	"iter"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/coordinator"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// SessionFeatureBroker is the broker surface used for naming, waits, pauses and rotation.
type SessionFeatureBroker interface {
	Record(context.Context, string) (orchestrator.Record, string, error)
	Records(context.Context) ([]orchestrator.Record, []orchestrator.Unreadable, error)
	RunEffects(context.Context, []int64)
	RootAssignmentByID(context.Context, string) (orchestrator.RootAssignment, error)
	MilestoneHandoffForLine(context.Context, string) (orchestrator.Handoff, bool)
	NameHandoff(context.Context, string, string) (orchestrator.Handoff, bool, error)
	Handoffs(context.Context) ([]orchestrator.Handoff, error)
	LiveRootSession(context.Context, string) (session.Session, error)
	RequestPause(context.Context, orchestrator.PauseRequest) (store.PauseRow, error)
	PauseReceipt(context.Context, string, string, string) (store.PauseRow, error)
	WakePause(context.Context, string, string) (store.PauseRow, error)
	RetryPauseDelivery(context.Context, string) (store.PauseRow, error)
}

// SessionNamingHost reads the provider-owned conversation and persists native titles.
type SessionNamingHost interface {
	PromptContext(session.Session) (string, string)
	FirstRequest(context.Context, session.Session) (string, error)
	Transcript(session.Session, int) (contract.TranscriptPage, error)
	ClaimAutomaticName(context.Context, session.Session) (bool, error)
	SaveAutomaticName(context.Context, session.Session, string) error
}

type SessionFeatureListRow struct {
	TerminalID     string
	ConversationID string
	Assistant      contract.Assistant
	Label          string
	Identity       contract.IdentityBinding
	Current        bool
}

type SessionFeatureList struct {
	Rows          iter.Seq[SessionFeatureListRow]
	Count         int
	Complete      bool
	CloudComplete bool
}

// SessionFeaturesRuntime contains the shared producers and operations used by the
// optional Session features. All callbacks are bound before serving requests.
type SessionFeaturesRuntime struct {
	Store               *store.Store
	Broker              SessionFeatureBroker
	OwnedHost           func(session.Assistant) SessionNamingHost
	RecordPath          func(session.Session) string
	OwnOverlay          func(context.Context, []ownrecords.Live) (ownrecords.Own, error)
	ProjectLabel        func(string) string
	Find                func(context.Context, string) (session.Session, error)
	AdmitPinnedTarget   func(http.ResponseWriter, *http.Request, string) bool
	NotificationEnabled func(string) bool
	PromptChanged       func(string)
	ReadingWithin       func(context.Context, time.Duration) session.Inventory
	FreshReading        func(context.Context) session.Inventory
	SessionList         func() SessionFeatureList
	PublishedList       func() SessionFeatureList
	FreshList           func(time.Time) (SessionFeatureList, error)
	HasProject          func(context.Context, string) bool
	BoundCoordinator    func(context.Context, string) bool
	IntentPlaces        func(context.Context) []projects.Place
	AvailableAssistants func() []contract.StartAssistant
}

// SessionFeaturesRuntimeFor connects feature code to the existing shared producers.
func SessionFeaturesRuntimeFor(s *Server) SessionFeaturesRuntime {
	rt := SessionFeaturesRuntime{
		Store: s.store,
		OwnedHost: func(assistant session.Assistant) SessionNamingHost {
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
		AdmitPinnedTarget:   s.admitPinnedTarget,
		NotificationEnabled: s.notificationEnabled,
		PromptChanged:       s.sessionPromptChanged,
		ReadingWithin:       s.readingWithin,
		FreshReading:        s.freshReading,
		SessionList:         func() SessionFeatureList { return projectSessionFeatureList(s.lists().snapshot()) },
		PublishedList: func() SessionFeatureList {
			list, _ := s.lists().sessions.peek()
			return projectSessionFeatureList(list)
		},
		FreshList: func(since time.Time) (SessionFeatureList, error) {
			list, err := s.lists().sessions.since(since)
			return projectSessionFeatureList(list), err
		},
		HasProject: func(ctx context.Context, key string) bool {
			has := s.workHooks().HasProject
			return has != nil && has(ctx, key)
		},
		BoundCoordinator: s.isBoundCoordinator,
		IntentPlaces: func(ctx context.Context) []projects.Place {
			return s.projectReaders().places.List(s.liveDirectories(ctx), 40)
		},
		AvailableAssistants: s.availableAssistants,
	}
	if s.broker != nil {
		rt.Broker = s.broker
	}
	if s.icons != nil {
		rt.ProjectLabel = s.icons.Label
	}
	return rt
}

// All traverses the producer's immutable snapshot. Callers may stop at the
// first matching row without copying the list.
func (list SessionFeatureList) All(yield func(SessionFeatureListRow) bool) {
	if list.Rows != nil {
		list.Rows(yield)
	}
}

func projectSessionFeatureList(snapshot sessionsSnapshotWire) SessionFeatureList {
	return SessionFeatureList{
		Count: len(snapshot.Sessions), Complete: snapshot.Scan.Complete, CloudComplete: cloudListComplete(snapshot.Scan),
		Rows: func(yield func(SessionFeatureListRow) bool) {
			for _, row := range snapshot.Sessions {
				if !yield(SessionFeatureListRow{TerminalID: row.ID, ConversationID: row.SessionID,
					Assistant: row.Assistant, Label: row.Label, Identity: row.Identity,
					Current: row.Source != nil && row.Source.Freshness == contract.SourceFreshnessCurrent}) {
					return
				}
			}
		},
	}
}

func (s *Server) isBoundCoordinator(ctx context.Context, conversation string) bool {
	if conversation == "" {
		return false
	}
	c := s.coordinator()
	c.Read = s.freshReading
	st, err := c.State(ctx)
	return err == nil && st.Record != nil && st.Liveness == coordinator.Online && st.Record.ConversationID == conversation
}

func (s *Server) sessionPromptChanged(id string) {
	if s.screenBus != nil {
		s.screenBus.publish(id, "prompt-suggestion")
	}
	if screens := sessionScreens(s); screens != nil {
		screens.PromptChanged()
	}
}

// ObserveSessionRecaps attaches the book to the shared inventory producer.
func (s *Server) ObserveSessionRecaps(observe func(context.Context, session.Inventory)) {
	if s.readings != nil {
		s.readings.Observe(observe)
	}
}

func (s *Server) readingWithin(ctx context.Context, age time.Duration) session.Inventory {
	if s.readings == nil {
		return s.inventory.Read(ctx)
	}
	return s.readings.Within(ctx, age)
}

// SessionRecordsContext is the independent deadline for reading durable Session records.
func SessionRecordsContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return recordsContext(ctx)
}

// SessionLiveRecord projects a Session into the identity used by stored records.
func SessionLiveRecord(item session.Session) ownrecords.Live { return liveOf(item) }

// SessionRowLabel resolves the common title ladder used by the fleet list.
func SessionRowLabel(item session.Session, titles ownrecords.Titles, project string) string {
	return rowLabel(item, titles, project)
}

// PromptSuggestionSetting is the shared switch for suggestions from completed turns.
const PromptSuggestionSetting = "prompt_suggestions"
