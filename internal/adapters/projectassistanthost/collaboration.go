package projectassistanthost

import (
	"context"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (w NativeWork) ListBots(ctx context.Context, q pa.BotDirectoryQuery) (pa.BotDirectoryPage, error) {
	if w.listBots == nil {
		return pa.BotDirectoryPage{}, failure(pa.Disabled, "collaboration_tools")
	}
	return w.listBots(ctx, q)
}
func (w NativeWork) MessageBot(ctx context.Context, q pa.BotMessageRequest) (pa.Exchange, error) {
	if w.messageBot == nil {
		return pa.Exchange{}, failure(pa.Disabled, "collaboration_tools")
	}
	return w.messageBot(ctx, q)
}

// AskPerson only creates a decision offer; nothing on this surface answers one.
func (w NativeWork) AskPerson(ctx context.Context, q pa.AskPersonRequest) (pa.PermissionOffer, error) {
	if w.askPerson == nil {
		return pa.PermissionOffer{}, failure(pa.Disabled, "decision_tools")
	}
	return w.askPerson(ctx, q)
}

// ListQuestions lists the open questions in this Bot's visible chat.
func (w NativeWork) ListQuestions(ctx context.Context) ([]pa.PendingQuestion, error) {
	if w.listQuestions == nil {
		return nil, failure(pa.Disabled, "decision_tools")
	}
	return w.listQuestions(ctx)
}

// WithdrawQuestion withdraws one of this Bot's open questions; it never
// answers one.
func (w NativeWork) WithdrawQuestion(ctx context.Context, q pa.WithdrawQuestionRequest) (pa.PermissionOffer, error) {
	if w.withdrawQuestion == nil {
		return pa.PermissionOffer{}, failure(pa.Disabled, "decision_tools")
	}
	return w.withdrawQuestion(ctx, q)
}

func (h *Host) CollaborationUsage(ctx context.Context) (int64, int64, error) {
	h.mu.Lock()
	s := h.store
	h.mu.Unlock()
	if s == nil {
		return 0, 0, failure(pa.Disabled, "collaboration_store")
	}
	return s.CollaborationUsage(ctx, h.o.MachineID)
}

type peerTurnLookup interface {
	Turn(context.Context, pa.BotKey, string) (pa.Turn, error)
	Exchange(context.Context, pa.BotKey, string) (pa.Exchange, error)
}

// personRootedPeerRequest preserves the existing dispatch path for a peer
// request sent directly from a user turn. Forwarding does not delegate it.
func personRootedPeerRequest(ctx context.Context, look peerTurnLookup, bot pa.Bot, turn pa.Turn) bool {
	if turn.Origin != pa.BotRequestOrigin || turn.Room != nil || turn.Network != nil || turn.RoutineRunID != "" || turn.ExchangeID == "" {
		return false
	}
	x, err := look.Exchange(ctx, bot.Key, turn.ExchangeID)
	if err != nil || x.Source.Key.MachineID != bot.Key.MachineID || x.Recipient().Key != bot.Key || x.RequestTurnID != turn.ID {
		return false
	}
	src, err := look.Turn(ctx, x.Source.Key, x.SourceTurnID)
	return err == nil && src.Fence.Key == x.Source.Key && src.Fence.ConversationID == x.Source.ConversationID &&
		pa.DirectUserTurn(src) && src.MessageID != ""
}
