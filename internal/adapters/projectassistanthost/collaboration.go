package projectassistanthost

import (
	"context"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (w NativeWork) ListBots(ctx context.Context, q pa.BotDirectoryQuery) (pa.BotDirectoryPage, error) {
	if !w.caps.team || w.scope == nil {
		return pa.BotDirectoryPage{}, failure(pa.Disabled, "collaboration_tools")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return pa.BotDirectoryPage{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "listBots"); e != nil {
		return pa.BotDirectoryPage{}, e
	}
	return s.r.Collaboration.ListBots(ctx, s.q.Binding.Fence, s.turnID, q)
}

func (w NativeWork) MessageBot(ctx context.Context, q pa.BotMessageRequest) (pa.Exchange, error) {
	if !w.caps.team || w.scope == nil {
		return pa.Exchange{}, failure(pa.Disabled, "collaboration_tools")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return pa.Exchange{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "messageBot"); e != nil {
		return pa.Exchange{}, e
	}
	return s.r.Collaboration.MessageBot(ctx, s.q.Binding.Fence, s.turnID, q)
}

// AskPerson only creates a decision offer; nothing on this surface answers one.
func (w NativeWork) AskPerson(ctx context.Context, q pa.AskPersonRequest) (pa.PermissionOffer, error) {
	if !w.caps.team || w.scope == nil {
		return pa.PermissionOffer{}, failure(pa.Disabled, "decision_tools")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return pa.PermissionOffer{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "askPerson"); e != nil {
		return pa.PermissionOffer{}, e
	}
	return s.r.Decisions.AskPerson(ctx, s.q.Binding.Fence, s.turnID, q)
}

// RequestSecret creates a one-time Secret Handoff card in the Bot's main chat.
// It refuses peer-request workers in v1 and never handles secret values.
func (w NativeWork) RequestSecret(ctx context.Context, q pa.RequestSecretInput) (pa.PermissionOffer, error) {
	if !w.caps.team || w.scope == nil {
		return pa.PermissionOffer{}, failure(pa.Disabled, "secret_handoff")
	}
	if w.peerRequest {
		return pa.PermissionOffer{}, failure(pa.ScopeDenied, "secret_handoff_origin")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return pa.PermissionOffer{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "requestSecret"); e != nil {
		return pa.PermissionOffer{}, e
	}
	return s.r.Decisions.RequestSecret(ctx, s.q.Binding.Fence, s.turnID, q)
}

// ListQuestions lists the open questions in this Bot's visible chat.
func (w NativeWork) ListQuestions(ctx context.Context) ([]pa.PendingQuestion, error) {
	if !w.caps.team || w.scope == nil {
		return nil, failure(pa.Disabled, "decision_tools")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return nil, e
	}
	defer cancel()
	return s.r.Decisions.ListQuestions(ctx, s.q.Binding.Fence, s.turnID)
}

// WithdrawQuestion withdraws one of this Bot's open questions; it never
// answers one.
func (w NativeWork) WithdrawQuestion(ctx context.Context, q pa.WithdrawQuestionRequest) (pa.PermissionOffer, error) {
	if !w.caps.team || w.scope == nil {
		return pa.PermissionOffer{}, failure(pa.Disabled, "decision_tools")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return pa.PermissionOffer{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "withdrawQuestion"); e != nil {
		return pa.PermissionOffer{}, e
	}
	return s.r.Decisions.WithdrawQuestion(ctx, s.q.Binding.Fence, s.turnID, q)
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
