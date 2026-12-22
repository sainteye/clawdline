package projectassistant

import (
	"context"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// SessionResetter starts a fresh provider session for a Bot's conversation.
// It is exported so a runtime wrapped in another package, such as the Host's
// facade, can forward it; an unexported method can only be satisfied here.
type SessionResetter interface {
	NewSession(context.Context, pa.Command, int64) (pa.Receipt, error)
}

var _ SessionResetter = (*Engine)(nil)

func (r *Engine) NewSession(ctx context.Context, command pa.Command, expected int64) (pa.Receipt, error) {
	a, err := r.acquire(command.Key)
	if err != nil {
		return pa.Receipt{}, err
	}
	defer r.release(a)
	a.mu.Lock()
	defer a.mu.Unlock()

	if prior, err := replayCommand(ctx, r.o.Repository, command, pa.EditOperation); err != nil || prior != nil {
		if err != nil {
			return pa.Receipt{}, err
		}
		return *prior, nil
	}
	bot, err := r.o.Repository.Bot(ctx, a.key)
	if err != nil {
		return pa.Receipt{}, err
	}
	if bot.Version != expected {
		return pa.Receipt{}, runtimeFailure(pa.StaleVersion, "bot")
	}
	if err = r.authorized(ctx, a.key, bot.Project); err != nil {
		return pa.Receipt{}, err
	}
	chat, err := r.o.Repository.Conversation(ctx, a.key, bot.ConversationID)
	if err != nil {
		return pa.Receipt{}, err
	}
	pending, err := r.o.Repository.PendingTurns(ctx, a.key)
	if err != nil {
		return pa.Receipt{}, err
	}
	var acknowledged []string
	acknowledgedSet := map[string]bool{}
	var events []pa.Event
	var queuedTurns []pa.Turn
	for _, t := range pending {
		switch t.State {
		case pa.TurnUnknown:
			if chat.ActiveTurnID == t.ID {
				chat.ActiveTurnID = ""
			}
			settled := t.AcknowledgeUnknown()
			acknowledged = append(acknowledged, settled.ID)
			acknowledgedSet[settled.ID] = true
			events = append(events, pa.Event{Fence: settled.Fence, Kind: pa.TurnUpdated, Turn: &settled})
		case pa.TurnQueued, pa.TurnAccepted:
			queuedTurns = append(queuedTurns, t)
		}
	}
	chat.SessionResetGeneration = chat.Generation
	chat.SessionResetAfter = chat.LastMessageSeq
	chat.ContextUsage = pa.ContextSample{}
	receipt, err := mutateBot(ctx, r.o, bot, Mutation{
		Command: command, Conversation: &chat, AcknowledgeUnknown: acknowledged,
		StartFreshSession: true, Receipt: pa.Receipt{State: pa.EffectAccepted, ResourceID: chat.ID},
		Events: events,
	})
	if err != nil {
		return pa.Receipt{}, err
	}
	// Cancel queued restart continuations whose source was just acknowledged
	// or is the active turn being stopped, so they do not fail with resume_unsupported.
	hasRunnableQueued := false
	for _, qt := range queuedTurns {
		if source := pa.RestartSourceTurn(qt); source != "" && (acknowledgedSet[source] || source == chat.ActiveTurnID) {
			_ = r.attempts.finishLocked(ctx, a, qt, pa.TurnCancelled, "", nil)
			continue
		}
		hasRunnableQueued = true
	}
	// The runtime owns this turn until its cancellation and terminal state have
	// settled. Mark it for acknowledgement on clean exit so queued turns wake.
	if chat.ActiveTurnID != "" && chat.ActiveTurnID == a.turnID {
		a.resetTurnID = chat.ActiveTurnID
		a.stopped.Store(true)
		if a.cancel != nil {
			a.cancel()
		}
	} else if hasRunnableQueued && chat.ActiveTurnID == "" {
		r.setProject(a, bot.Project)
		r.kickLocked(a)
	}
	return receipt, nil
}
