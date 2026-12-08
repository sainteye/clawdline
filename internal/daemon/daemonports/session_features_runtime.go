package daemonports

import (
	"context"
	"iter"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// SessionFeatureBroker is the broker surface used for naming, waits, pauses and rotation.
type SessionFeatureBroker interface {
	Record(context.Context, string) (brokerstate.Record, string, error)
	Records(context.Context) ([]brokerstate.Record, []outboxsvc.Unreadable, error)
	RunRecorded(context.Context, []int64) []outboxsvc.Result
	RootAssignmentByID(context.Context, string) (model.RootAssignment, error)
	MilestoneHandoffForLine(context.Context, string) (brokerstate.Handoff, bool)
	NameHandoff(context.Context, string, string) (brokerstate.Handoff, bool, error)
	Handoffs(context.Context) ([]brokerstate.Handoff, error)
	LiveRootSession(context.Context, string) (session.Session, error)
	RequestPause(context.Context, beatsvc.PauseRequest) (ledger.PauseRow, error)
	PauseReceipt(context.Context, string, string, string) (ledger.PauseRow, error)
	WakePause(context.Context, string, string) (ledger.PauseRow, error)
	RetryPauseDelivery(context.Context, string) (ledger.PauseRow, error)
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
	RecheckPinnedTarget func(http.ResponseWriter, *http.Request, string) bool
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

// All traverses the producer's immutable snapshot. Callers may stop at the
// first matching row without copying the list.
func (list SessionFeatureList) All(yield func(SessionFeatureListRow) bool) {
	if list.Rows != nil {
		list.Rows(yield)
	}
}

// SessionRecordsContext is the independent deadline for reading durable Session records.
func SessionRecordsContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return recordsContext(ctx)
}

// SessionLiveRecord projects a Session into the identity used by stored records.
func SessionLiveRecord(item session.Session) ownrecords.Live { return liveOf(item) }

// PromptSuggestionSetting is the shared switch for suggestions from completed turns.
const PromptSuggestionSetting = "prompt_suggestions"
