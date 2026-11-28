package projectassistantstore

import (
	"context"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// sameProjectPeerActor resolves the visible recipient of the active exchange
// and the Bot that sent it. A private worker only acts for that recipient.
func sameProjectPeerActor(ctx context.Context, r reader, a aggregate, turn pa.Turn, field string) (pa.Bot, pa.BotKey, error) {
	fence := turn.Fence
	x, err := exchangeRead(ctx, r, fence.Key.MachineID, turn.ExchangeID)
	if err != nil {
		return pa.Bot{}, pa.BotKey{}, err
	}
	if x.Recipient() != (pa.ExchangeEndpoint{Key: fence.Key, ConversationID: fence.ConversationID}) ||
		x.RequestTurnID != turn.ID || x.Project != fence.Project || x.DestinationProject() != fence.Project {
		return pa.Bot{}, pa.BotKey{}, failure(pa.ScopeDenied, field)
	}
	if a.BackgroundOwner == nil {
		return a.Bot, x.Source.Key, nil
	}
	if *a.BackgroundOwner != x.Target.Key {
		return pa.Bot{}, pa.BotKey{}, failure(pa.ScopeDenied, field)
	}
	owner, err := load(ctx, r, *a.BackgroundOwner)
	if err != nil {
		return pa.Bot{}, pa.BotKey{}, err
	}
	if owner.Conversation.ID != x.Target.ConversationID {
		return pa.Bot{}, pa.BotKey{}, failure(pa.StaleGeneration, field)
	}
	return owner.Bot, x.Source.Key, nil
}

func (s *Store) BotRequestChecklistParticipants(ctx context.Context, fence pa.Fence, turnID string) (pa.Bot, pa.BotKey, error) {
	tx, err := s.reader.BeginTx(ctx, nil)
	if err != nil {
		return pa.Bot{}, pa.BotKey{}, err
	}
	defer tx.Rollback()
	a, err := load(ctx, tx, fence.Key)
	if err != nil {
		return pa.Bot{}, pa.BotKey{}, err
	}
	turn, err := exchangeActive(a, fence, turnID)
	if err != nil {
		return pa.Bot{}, pa.BotKey{}, err
	}
	if turn.Origin != pa.BotRequestOrigin {
		return pa.Bot{}, pa.BotKey{}, failure(pa.ScopeDenied, "bot_request_check")
	}
	recipient, source, err := sameProjectPeerActor(ctx, tx, a, turn, "bot_request_check")
	if err == nil && (recipient.Hidden || recipient.Project != fence.Project) {
		err = failure(pa.ScopeDenied, "bot_request_check")
	}
	return recipient, source, err
}
