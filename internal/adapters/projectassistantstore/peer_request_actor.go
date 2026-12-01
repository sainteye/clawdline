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
