package botsvc

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// SessionObservation reads matching live executor evidence once per observation.
type SessionObservation struct {
	Lookup       func(context.Context, string, string) (session.Session, bool, bool)
	ProcessStart func(int) time.Time
	Tail         func(session.Session) string
	Now          func() time.Time
}

type ChildObservation struct {
	State               model.State
	AwaitingDialogSince time.Time
	DeliveryUnknown     bool
	ExpectedReportRound int
	Executor            ChildExecutor
}

// ChildExecutor is the saved Work Session identity.
type ChildExecutor struct {
	Terminal     string
	Conversation string
	Assistant    string
	Backend      string
}

func (e ChildExecutor) Matches(s session.Session) bool {
	return e.Conversation != "" && e.Terminal == s.ID && e.Conversation == s.ConversationID &&
		e.Assistant == string(s.Assistant) && s.IsAssistant()
}

func ObserveChildWorkSession(ctx context.Context, observation SessionObservation, r ChildObservation) *pa.WorkSessionObservation {
	obs := &pa.WorkSessionObservation{
		State:            "offline",
		WaitingForPerson: !r.AwaitingDialogSince.IsZero(),
	}
	obs.DeliveryUnknown = r.DeliveryUnknown
	obs.ExpectedReportRound = r.ExpectedReportRound
	if r.Executor.Terminal == "" || observation.Lookup == nil {
		if r.State == model.StateQueued || r.State == model.StateSpawning {
			obs.State = "unknown"
		}
		return obs
	}
	s, ok, complete := observation.Lookup(ctx, r.Executor.Terminal, r.Executor.Backend)
	matched := ok && ((r.Executor.Conversation == "" && s.IsAssistant()) || r.Executor.Matches(s))
	if !matched {
		if !complete {
			obs.State = "unknown"
		}
		return obs
	}
	observation.fill(obs, s)
	return obs
}

func ObserveRootWorkSession(ctx context.Context, observation SessionObservation, a model.RootAssignment) *pa.WorkSessionObservation {
	obs := &pa.WorkSessionObservation{
		State:            "offline",
		WaitingForPerson: a.AwaitingDialogSince != 0,
	}
	if a.Executor == nil || a.Executor.TerminalID == "" || observation.Lookup == nil {
		if a.State == model.AssignmentAccepted || a.State == model.AssignmentTerminalOpened {
			obs.State = "unknown"
		}
		return obs
	}
	s, ok, complete := observation.Lookup(ctx, a.Executor.TerminalID, a.Executor.Backend)
	if !ok || !RootExecutorMatchesWithProcessStart(a, s, observation.ProcessStart) {
		if !complete {
			obs.State = "unknown"
		}
		return obs
	}
	observation.fill(obs, s)
	return obs
}

// RootConversationMatches verifies that conversationID belongs to the Root's
// recorded executor (closed or live), preventing a reused terminal's event from
// being attached to an older Root.
func RootConversationMatches(ctx context.Context, observation SessionObservation, a model.RootAssignment, conversationID string) bool {
	if conversationID == "" {
		return true
	}
	if a.Closure != nil && a.Closure.ConversationID != "" {
		return a.Closure.ConversationID == conversationID
	}
	if a.Executor == nil || a.Executor.TerminalID == "" || observation.Lookup == nil {
		return false
	}
	s, ok, _ := observation.Lookup(ctx, a.Executor.TerminalID, a.Executor.Backend)
	return ok && RootExecutorMatchesWithProcessStart(a, s, observation.ProcessStart) && s.ConversationID == conversationID
}

func (observation SessionObservation) fill(obs *pa.WorkSessionObservation, s session.Session) {
	if s.State != "" {
		obs.State = string(s.State)
	} else {
		obs.State = string(session.StateUnknown)
	}
	if s.Observation.Freshness != "" {
		obs.Freshness = string(s.Observation.Freshness)
	}
	if !s.Observation.ObservedAt.IsZero() {
		obs.ObservedAt = s.Observation.ObservedAt.UTC()
	}
	if s.State == session.StateWaiting || s.Menu != nil {
		obs.WaitingForPerson = true
	}
	if s.Activity.Known() {
		obs.LastActivityAt = s.Activity.At.UTC()
		if s.State == session.StateIdle {
			if d := observation.Now().Sub(s.Activity.At); d > 0 {
				obs.IdleSeconds = int64(d / time.Second)
			}
		}
	}
	if observation.Tail != nil {
		obs.LastOutput = observation.Tail(s)
	}
}
