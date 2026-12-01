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

// personRootedPeerRequest reports whether a local Bot-to-Bot request turn
// traces back through its exchange chain to a direct user turn within
// MaxCollaborationHops.
func personRootedPeerRequest(ctx context.Context, look peerTurnLookup, bot pa.Bot, turn pa.Turn) bool {
	if turn.Origin != pa.BotRequestOrigin || turn.Room != nil || turn.Network != nil || turn.RoutineRunID != "" {
		return false
	}
	key, cur := bot.Key, turn
	for range pa.MaxCollaborationHops {
		if cur.ExchangeID == "" {
			return false
		}
		x, err := look.Exchange(ctx, key, cur.ExchangeID)
		if err != nil {
			return false
		}
		if x.Source.Key.MachineID != key.MachineID || x.Recipient().Key != key || x.RequestTurnID != cur.ID {
			return false
		}
		src, err := look.Turn(ctx, x.Source.Key, x.SourceTurnID)
		if err != nil {
			return false
		}
		if src.Fence.Key != x.Source.Key || src.Fence.ConversationID != x.Source.ConversationID {
			return false
		}
		if src.Room != nil || src.Network != nil || src.RoutineRunID != "" {
			return false
		}
		switch src.Origin {
		case pa.UserOrigin, "":
			return src.MessageID != ""
		case pa.BotRequestOrigin:
			key, cur = x.Source.Key, src
		default:
			return false
		}
	}
	return false
}
