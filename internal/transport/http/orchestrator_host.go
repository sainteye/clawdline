package http

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// screen is the sessions on screen, for resolving which tab a task's root is
// in. The session list keeps the last one it built; a task list asked for when
// nobody has read the sessions lately reads the machine itself.
func (s *Server) screen(ctx context.Context) []ownrecords.OnScreen {
	if held := s.lastScreen.Load(); held != nil && time.Since(held.at) < screenMaxAge {
		return held.rows
	}
	inv := s.reading(ctx)
	rows := onScreen(inv.Sessions)
	s.lastScreen.Store(&screenReading{at: time.Now(), rows: rows})
	return rows
}

const screenMaxAge = 10 * time.Second

type screenReading struct {
	at   time.Time
	rows []ownrecords.OnScreen
}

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

// OrchestratorHostPorts returns callbacks shared with the remaining core handlers.
func (s *Server) OrchestratorHostPorts() OrchestratorHostPorts {
	return OrchestratorHostPorts{
		Screen: s.screen, FirstTaskPage: func() (contract.TaskList, error) { return s.lists().taskList() },
		PublishedSessions: s.orchestratorPublishedSessions, BoardTitles: s.ownBoardTitles,
		ItemLandings: s.itemLandings, WorkCloseAmendment: s.brokerWorkCloseAmendment,
		Quota: func(assistant string, at time.Time) limits.Quota { return s.quotaReader().Quota(assistant, at) },
		SettleAssignments: func(ctx context.Context) {
			if settle := s.workHooks().SettleAwaitedAssignments; settle != nil {
				settle(ctx)
			}
		},
		RunScheduledCloses: s.runScheduledCloses,
		RunWorkAutoClose: func(ctx context.Context, tick time.Duration) {
			if run := s.workHooks().RunAutoClose; run != nil {
				run(ctx, tick)
			}
		},
		SendGateFeedback: func(ctx context.Context, target, body string) error {
			_, err := s.actions().SendIfIdle(ctx, target, body)
			return err
		},
		GateOwnerLive: func(ctx context.Context, target string) bool {
			_, err := s.actions().Find(ctx, target)
			return err == nil
		},
	}
}

func (s *Server) orchestratorPublishedSessions(ctx context.Context, inv session.Inventory) PublishedSessions {
	snap := s.sessionsPayloadFrom(ctx, inv)
	out := PublishedSessions{At: snap.At, Rows: make([]PublishedSession, 0, len(snap.Sessions))}
	for _, row := range snap.Sessions {
		out.Rows = append(out.Rows, PublishedSession{SessionRow: row.SessionRow, PersonNeeded: row.WorkPersonNeeded})
	}
	return out
}

// SetOrchestratorBroker connects the broker to core callers during daemon construction.
func (s *Server) SetOrchestratorBroker(b *orchestrator.Broker) { s.broker = b }

// NoteSlowDetail records a handler's measured stages with the request.
func NoteSlowDetail(r *http.Request, detail string) { noteSlowDetail(r, detail) }

// WireWindows converts quota windows to their Session and assistant wire shape.
func WireWindows(windows []limits.Window) []contract.SessionLimitWindow { return wireWindows(windows) }

// AgeSeconds reports the age of an observation for quota responses.
func AgeSeconds(observedAt int64, now time.Time) *int64 { return ageSeconds(observedAt, now) }

// BrokerNoticeCountsWire converts notice ledger tallies to diagnostic counters.
func BrokerNoticeCountsWire(counts store.NoticeCounts, now time.Time) contract.BrokerNoticeCounts {
	return brokerNoticeCountsWire(counts, now)
}

// CompletionTaskSecret reads the credential carried by a task-completion request.
func CompletionTaskSecret(r *http.Request) string { return completionTaskSecret(r) }

// WorkArgumentDetails supplies the recovery fields for a malformed work command.
func WorkArgumentDetails(code string) map[string]any { return workArgumentDetails(code) }

const eventSessionDelivered = "session.delivered"

func (s *Server) tasksPayload(ctx context.Context, cursor, limit int) (contract.TaskList, error) {
	if page := s.orchestratorHooks().TaskPage; page != nil {
		return page(ctx, cursor, limit)
	}
	return contract.TaskList{}, errOrchestratorRecordsUnavailable
}

func (s *Server) ownOverlay(ctx context.Context, lives []ownrecords.Live) (ownrecords.Own, error) {
	if read := s.orchestratorHooks().OwnOverlay; read != nil {
		return read(ctx, lives)
	}
	return ownrecords.Own{}, errOrchestratorRecordsUnavailable
}

func (s *Server) ownOverlayOf(ctx context.Context, lives []ownrecords.Live, tasks []orchestrator.Record,
	unreadable []orchestrator.Unreadable, readErr error) (ownrecords.Own, error) {
	if read := s.orchestratorHooks().OwnOverlayOf; read != nil {
		return read(ctx, lives, tasks, unreadable, readErr)
	}
	return ownrecords.Own{}, errOrchestratorRecordsUnavailable
}

func (s *Server) lifecycleEvidence() projects.TaskEvidence {
	if read := s.orchestratorHooks().LifecycleEvidence; read != nil {
		return read()
	}
	return projects.TaskEvidence{}
}

func (s *Server) taskProjectDirs() []string {
	if read := s.orchestratorHooks().TaskProjectDirs; read != nil {
		return read()
	}
	return nil
}

var errOrchestratorRecordsUnavailable = errors.New("orchestrator records are not attached")

// SessionRowLabel computes a Session label from its projected titles and project.
func SessionRowLabel(item session.Session, titles ownrecords.Titles, project string) string {
	return rowLabel(item, titles, project)
}
