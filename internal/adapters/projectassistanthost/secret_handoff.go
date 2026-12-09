package projectassistanthost

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// ResolveSecretHandoff verifies that this active main-chat Bot caller owns
// handoffID and returns its memory-store scope plus a callback that marks the
// offer consumed once delivered.
func (a AgentCaller) ResolveSecretHandoff(ctx context.Context, handoffID string) (scope string, markUsed func(context.Context) error, status int, code string, detail string) {
	if a.resolveSecret == nil || handoffID == "" {
		return "", nil, http.StatusNotFound, "secret_handoff_unavailable", "This Secret Handoff is not available to this Session."
	}
	return a.resolveSecret(ctx, handoffID)
}

func resolveAgentSecretHandoff(
	ctx context.Context,
	st *projectassistantstore.Store,
	clock func() time.Time,
	key pa.BotKey,
	peerRequest bool,
	alive func() bool,
	handoffID string,
) (scope string, markUsed func(context.Context) error, status int, code string, detail string) {
	if peerRequest || st == nil || handoffID == "" {
		return "", nil, http.StatusNotFound, "secret_handoff_unavailable", "This Secret Handoff is not available to this Session."
	}
	if alive != nil && !alive() {
		return "", nil, http.StatusConflict, "secret_handoff_target_changed", "The target Bot turn is no longer active."
	}
	offer, err := st.Permission(ctx, key, handoffID)
	if err != nil || offer.Kind != pa.SecretHandoffOfferKind || offer.SecretHandoff == nil {
		return "", nil, http.StatusNotFound, "secret_handoff_unavailable", "This Secret Handoff is not available to this Session."
	}
	bot, err := st.Bot(ctx, key)
	if err != nil || bot.Hidden || offer.Fence.ConversationID != bot.ConversationID {
		return "", nil, http.StatusConflict, "secret_handoff_target_changed", "The target Bot conversation is no longer active."
	}
	if offer.SecretHandoff.Status != pa.SecretHandoffStatusReceived {
		return "", nil, http.StatusConflict, "secret_handoff_unavailable", "The value was already claimed, expired, or has not arrived."
	}
	mark := func(markCtx context.Context) error {
		_, err := st.MarkSecretHandoffUsed(markCtx, bot.Key, handoffID, clock())
		return err
	}
	return pa.BotSecretScope(bot.Key, bot.ConversationID), mark, http.StatusOK, "", ""
}
