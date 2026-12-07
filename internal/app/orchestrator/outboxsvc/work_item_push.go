package outboxsvc

import (
	"context"
	"encoding/json"

	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// EffectWorkItemCompletedPush is the one notification a Board item owes when
// it enters done. It uses the shared outbox so completion and the intent to
// notify are atomic, while the network call stays outside the write lock.
const EffectWorkItemCompletedPush = "work.item.completed.push"

// WorkItemCompletedPush carries words fixed when the item completed. A
// recovery that sends it later therefore describes the completion that
// actually recorded the effect, and Terminal keeps a tap pointed at its
// owning Session when that Session is still present.
type WorkItemCompletedPush struct {
	WorkID   string `json:"work_id"`
	Terminal string `json:"terminal,omitempty"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Tag      string `json:"tag"`
}

func (s *Service[R]) RunWorkItemCompletedPush(ctx context.Context, e ledger.Effect) Result {
	var p WorkItemCompletedPush
	if err := json.Unmarshal(e.Payload, &p); err != nil || p.WorkID == "" || p.WorkID != e.Subject || p.Title == "" || p.Body == "" {
		return Result{State: ledger.EffectFailed, Outcome: "the effect carries no completed work item"}
	}
	if !s.PushEnabled("push_on_board_done", true) {
		return Result{State: ledger.EffectDone, Outcome: "disabled_by_user"}
	}
	if !s.CanPush() {
		return Result{State: ledger.EffectFailed, Outcome: "this daemon cannot push"}
	}
	sent, failed, err := s.SendPush(ctx, p.Title, p.Body, p.Terminal, p.Tag, PushDestination{})
	body, _ := json.Marshal(map[string]any{"effect": e.ID, "terminal": p.Terminal, "sent": sent, "failed": failed})
	events := []ledger.Event{{Kind: "work.item.completed.pushed", Subject: p.WorkID, Payload: body}}
	switch {
	case err != nil:
		return Result{State: ledger.EffectFailed, Outcome: err.Error(), Events: events}
	case sent == 0 && failed == 0:
		return Result{State: ledger.EffectDone, Outcome: "not_subscribed", Events: events}
	case sent == 0:
		return Result{State: ledger.EffectFailed, Outcome: "no push service accepted it", Events: events}
	default:
		return Result{State: ledger.EffectDone, Outcome: "pushed", Events: events}
	}
}
