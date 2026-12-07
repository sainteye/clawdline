package orchestrator

import (
	"context"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// ObserveAssistantWorkSession reads the current live state and scrubbed recent
// output of a child task or Bot-opened Root owned by actor. It never mutates,
// resumes or wakes the target Session.
func (b *Broker) ObserveAssistantWorkSession(ctx context.Context, actor pa.AssistantExecutionActor, taskID string) (*pa.WorkSessionObservation, error) {
	if _, err := b.assistantAuthority().verify(ctx, actor, pa.ReadWork); err != nil {
		return nil, err
	}
	if !IsTaskID(taskID) {
		return nil, assistantFailure(pa.Invalid, "task_id")
	}
	r, _, err := b.Record(ctx, taskID)
	if err == nil {
		if !b.ownsAssistantWork(ctx, r.AssistantOwner, actor) {
			return nil, assistantFailure(pa.ScopeDenied, "work_owner")
		}
		return b.observeChildWorkSession(ctx, r), nil
	}
	if !isNotFound(err) {
		return nil, err
	}
	a, rootErr := b.RootAssignmentByID(ctx, taskID)
	if rootErr != nil {
		return nil, rootErr
	}
	if !b.ownsAssistantWork(ctx, rootAssistantOwner(a.BotOwner), actor) {
		return nil, assistantFailure(pa.ScopeDenied, "work_owner")
	}
	return b.observeRootWorkSession(ctx, a), nil
}

func (b *Broker) observeChildWorkSession(ctx context.Context, r Record) *pa.WorkSessionObservation {
	obs := &pa.WorkSessionObservation{
		State:            "offline",
		WaitingForPerson: !r.AwaitingDialogSince.IsZero(),
	}
	if r.AssistantReview != nil {
		obs.DeliveryUnknown = r.AssistantReview.DeliveryUnknown
		if !r.State.Terminal() {
			obs.ExpectedReportRound = r.expectedReportRound()
		}
	}
	if r.ChildTerminalID == "" || (b.Live == nil && b.Reading == nil) {
		if r.State == StateQueued || r.State == StateSpawning {
			obs.State = "unknown"
		}
		return obs
	}
	rd := b.read(ctx)
	s, ok := rd.session(r.ChildTerminalID)
	matched := ok && ((r.ChildConversationID == "" && s.IsAssistant()) || sameAssistantWorkSession(r, s))
	if !matched {
		if !rd.sourceComplete(r.ChildBackend) {
			obs.State = "unknown"
		}
		return obs
	}
	b.fillWorkSessionObservation(obs, s)
	return obs
}

func (b *Broker) observeRootWorkSession(ctx context.Context, a RootAssignment) *pa.WorkSessionObservation {
	obs := &pa.WorkSessionObservation{
		State:            "offline",
		WaitingForPerson: a.AwaitingDialogSince != 0,
	}
	if a.Executor == nil || a.Executor.TerminalID == "" || (b.Live == nil && b.Reading == nil) {
		if a.State == AssignmentAccepted || a.State == AssignmentTerminalOpened {
			obs.State = "unknown"
		}
		return obs
	}
	rd := b.read(ctx)
	s, ok := rd.session(a.Executor.TerminalID)
	if !ok || !b.RootExecutorMatches(a, s) {
		if !rd.sourceComplete(a.Executor.Backend) {
			obs.State = "unknown"
		}
		return obs
	}
	b.fillWorkSessionObservation(obs, s)
	return obs
}

// RootConversationMatches verifies that conversationID belongs to the Root's
// recorded executor (closed or live), preventing a reused terminal's event from
// being attached to an older Root.
func (b *Broker) RootConversationMatches(ctx context.Context, a RootAssignment, conversationID string) bool {
	if conversationID == "" {
		return true
	}
	if a.Closure != nil && a.Closure.ConversationID != "" {
		return a.Closure.ConversationID == conversationID
	}
	if a.Executor == nil || a.Executor.TerminalID == "" || (b.Live == nil && b.Reading == nil) {
		return false
	}
	s, ok := b.read(ctx).session(a.Executor.TerminalID)
	return ok && b.RootExecutorMatches(a, s) && s.ConversationID == conversationID
}

func (b *Broker) fillWorkSessionObservation(obs *pa.WorkSessionObservation, s session.Session) {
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
			if d := b.now().Sub(s.Activity.At); d > 0 {
				obs.IdleSeconds = int64(d / time.Second)
			}
		}
	}
	if b.Sessions != nil {
		obs.LastOutput = b.Sessions.WorkSessionTail(s)
	}
}
