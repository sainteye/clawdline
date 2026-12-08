package daemonports

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/taskstore"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func onScreen(items []session.Session) []ownrecords.OnScreen {
	out := make([]ownrecords.OnScreen, 0, len(items))
	for _, item := range items {
		if !item.IsAssistant() {
			continue
		}
		// A retained row is for drawing only. Stamping it into lastScreen as
		// just seen would let task placement turn an earlier observation into
		// a present-tense identity binding.
		if item.Observation.Freshness == session.FreshnessUnverified || item.Observation.Freshness == session.FreshnessMissing {
			continue
		}
		out = append(out, ownrecords.OnScreen{
			TerminalID:     item.ID,
			Assistant:      string(item.Assistant),
			ConversationID: item.ConversationID,
		})
	}
	return out
}

// PublishedSession is the task- and landing-relevant projection of a Session.
type PublishedSession struct {
	contract.SessionRow
	PersonNeeded *bool
}

// PublishedSessions carries the Session row projections plus their timestamp.
type PublishedSessions struct {
	Rows []PublishedSession
	At   int64
}

// OrchestratorHostPorts connects the coordination module to shared Session and
// Board operations while those handlers still live in transport.
type OrchestratorHostPorts struct {
	Screen             func(context.Context) []ownrecords.OnScreen
	FirstTaskPage      func() (contract.TaskList, error)
	PublishedSessions  func(context.Context, session.Inventory) PublishedSessions
	BoardTitles        func(context.Context, []ownrecords.Live, []orchestrator.RootAssignment) []ownrecords.BoardTitle
	ItemLandings       func(http.ResponseWriter, *http.Request, string)
	WorkCloseAmendment func(http.ResponseWriter, *http.Request, string)
	Quota              func(string, time.Time) limits.Quota
	SettleAssignments  func(context.Context)
	RunScheduledCloses func(context.Context, time.Duration)
	RunWorkAutoClose   func(context.Context, time.Duration)
	SendGateFeedback   func(context.Context, string, string) error
	GateOwnerLive      func(context.Context, string) bool
}

// NoteSlowDetail records a handler's measured stages with the request.
func NoteSlowDetail(r *http.Request, detail string) { httptransport.NoteSlowDetail(r, detail) }

// WireWindows converts quota windows to their Session and assistant wire shape.
func WireWindows(windows []limits.Window) []contract.SessionLimitWindow { return wireWindows(windows) }

// AgeSeconds reports the age of an observation for quota responses.
func AgeSeconds(observedAt int64, now time.Time) *int64 { return ageSeconds(observedAt, now) }

// BrokerNoticeCountsWire converts notice ledger tallies to diagnostic counters.
func BrokerNoticeCountsWire(counts taskstore.NoticeCounts, now time.Time) contract.BrokerNoticeCounts {
	return brokerNoticeCountsWire(counts, now)
}

// CompletionTaskSecret reads the credential carried by a task-completion request.
func CompletionTaskSecret(r *http.Request) string { return completionTaskSecret(r) }

// WorkArgumentDetails supplies the recovery fields for a malformed work command.
func WorkArgumentDetails(code string) map[string]any { return workArgumentDetails(code) }

const eventSessionDelivered = "session.delivered"

// SessionRowLabel computes a Session label from its projected titles and project.
func SessionRowLabel(item session.Session, titles ownrecords.Titles, project string) string {
	return rowLabel(item, titles, project)
}
