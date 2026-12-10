package botsvc

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const EffectBotEngineLimitPush = "bot.engine_limit.push"

type botEngineLimitPush struct {
	Bot          string         `json:"bot"`
	Conversation string         `json:"conversation"`
	Name         string         `json:"name"`
	Limit        pa.EngineLimit `json:"limit"`
}

func BotEngineLimitIntent(ctx context.Context, store EffectAppender, tx *sql.Tx, bot pa.Bot) error {
	p := botEngineLimitPush{Bot: bot.Key.BotID, Conversation: bot.ConversationID, Name: bot.Name, Limit: *bot.EngineLimit}
	payload, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tag := "bot-engine-limit-" + bot.Key.MachineID + "-" + bot.Key.BotID
	return store.AppendEffectTx(ctx, tx, ledger.Effect{Kind: EffectBotEngineLimitPush, Subject: tag, Payload: payload})
}

func runBotEngineLimitPush(ctx context.Context, delivery PushDelivery, e ledger.Effect) outboxsvc.Result {
	var p botEngineLimitPush
	if json.Unmarshal(e.Payload, &p) != nil || p.Bot == "" || p.Conversation == "" || p.Name == "" ||
		!p.Limit.Agent.Valid() || !pa.IsEngineLimit(p.Limit.Code) {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "invalid Bot engine limit intent"}
	}
	if !delivery.enabled("push_on_model_capacity") {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "disabled_by_user"}
	}
	if !delivery.canPush() {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "this daemon cannot push"}
	}
	dest := outboxsvc.PushDestination{Bot: p.Bot, Conversation: p.Conversation}
	sent, failed, err := delivery.Port.Send(ctx, p.Name, p.Limit.Description(delivery.Language()), "", e.Subject, dest)
	switch {
	case err != nil:
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: err.Error()}
	case sent == 0 && failed == 0:
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "not_subscribed"}
	case sent == 0:
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "no push service accepted it"}
	default:
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "pushed"}
	}
}
