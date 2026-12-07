package outboxsvc

import (
	"context"
	"encoding/json"

	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// The push a session standing on a question owes the person (app.Waiting,
// docs/push.md "有人在等你回答").
//
// It is one more kind on this outbox for the reason the capacity push is: the
// outbox is the daemon's one way to do something to the world after a commit
// (D08), and its recovery is what makes "once" hold across a crash — a push
// begun and never finished is recorded unknown and not sent again, because a
// push cannot be asked afterwards whether it went.

// EffectWaitingPush is the push one stopped session owes.
const EffectWaitingPush = "session.waiting.push"

// WaitingPush is what that push carries. The words were fixed when the stop
// was recorded, so a push a recovery runs late says what was true then.
type WaitingPush struct {
	// Key is the stop's subject: the terminal and the conversation in it.
	Key string `json:"key"`
	// Terminal is where tapping the notification lands (D24).
	Terminal string                `json:"terminal"`
	Title    string                `json:"title"`
	Body     string                `json:"body"`
	Tag      string                `json:"tag"`
	Custom   bool                  `json:"custom,omitempty"`
	Reason   session.ProviderBlock `json:"reason,omitempty"`
}

// RunWaitingPush sends one stopped session's push to every device that asked
// for notifications. Sent is what the push services accepted; whether a phone
// showed it is nothing a push service answers.
func (s *Service[R]) RunWaitingPush(ctx context.Context, e ledger.Effect) Result {
	var p WaitingPush
	if err := json.Unmarshal(e.Payload, &p); err != nil || p.Key == "" || p.Title == "" {
		return Result{State: ledger.EffectFailed, Outcome: "the effect carries no stop"}
	}
	preference := "push_on_waiting"
	switch p.Reason {
	case "":
	case session.ProviderBlockModelCapacity:
		preference = "push_on_model_capacity"
	default:
		return Result{State: ledger.EffectFailed, Outcome: "unknown provider block"}
	}
	if (!p.Custom || p.Reason != "") && !s.PushEnabled(preference, true) {
		return Result{State: ledger.EffectDone, Outcome: "disabled_by_user"}
	}
	if !s.CanPush() {
		return Result{State: ledger.EffectFailed, Outcome: "this daemon cannot push"}
	}
	sent, failed, err := s.SendPush(ctx, p.Title, p.Body, p.Terminal, p.Tag, PushDestination{})
	body, _ := json.Marshal(map[string]any{"effect": e.ID, "terminal": p.Terminal, "sent": sent, "failed": failed})
	events := []ledger.Event{{Kind: "session.waiting.pushed", Subject: p.Key, Payload: body}}
	switch {
	case err != nil:
		return Result{State: ledger.EffectFailed, Outcome: err.Error(), Events: events}
	case sent == 0 && failed == 0:
		// Nobody asked to be notified. The session is still drawn waiting on
		// every list, and there is nothing to retry.
		return Result{State: ledger.EffectDone, Outcome: "not_subscribed", Events: events}
	case sent == 0:
		return Result{State: ledger.EffectFailed, Outcome: "no push service accepted it", Events: events}
	}
	return Result{State: ledger.EffectDone, Outcome: "pushed", Events: events}
}
