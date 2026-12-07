package outboxsvc

import (
	"context"
	"encoding/json"

	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// The capacity register's pushes (design-decisions C4, docs/limits.md §4.5).
//
// The register is not the broker's, but the outbox is the daemon's one way to
// do something to the world after a commit (D08), and this broker is what runs
// it — including the recovery that settles, exactly once, an effect a process
// that has since died left behind. A capacity push is therefore one more kind
// here rather than a second outbox beside this one: the capacity beat records
// the `capacity.notify` event and this effect in one transaction, and hands
// the effect to RunEffects.

// EffectCapacityPush is the push one capacity notice owes.
const EffectCapacityPush = "capacity.push"

// CapacityPush is what a capacity push carries. The words were fixed when the
// notice was recorded, so a push run late — by a recovery after a crash —
// says what was true when the row crossed its line, and the state in it says
// which line that was.
type CapacityPush struct {
	Name  string `json:"name"`
	State string `json:"state"`
	From  string `json:"from,omitempty"`
	Used  int64  `json:"used"`
	Limit int64  `json:"limit"`
	Title string `json:"title"`
	Body  string `json:"body"`
	Tag   string `json:"tag"`
}

// RunCapacityPush sends one capacity notice to every device that asked for
// notifications. Tapping it opens this daemon's page; no session is its
// subject.
//
// Sent is what the push services accepted. Whether a phone showed it is
// nothing a push service answers, so it is not recorded as delivered.
func (s *Service[R]) RunCapacityPush(ctx context.Context, e ledger.Effect) Result {
	var p CapacityPush
	if err := json.Unmarshal(e.Payload, &p); err != nil || p.Name == "" || p.Title == "" {
		return Result{State: ledger.EffectFailed, Outcome: "the effect carries no notice"}
	}
	if !s.PushEnabled("push_on_capacity", true) {
		return Result{State: ledger.EffectDone, Outcome: "disabled_by_user"}
	}
	if !s.CanPush() {
		return Result{State: ledger.EffectFailed, Outcome: "this daemon cannot push"}
	}
	sent, failed, err := s.SendPush(ctx, p.Title, p.Body, "", p.Tag, PushDestination{})
	body, _ := json.Marshal(map[string]any{"name": p.Name, "state": p.State, "effect": e.ID,
		"sent": sent, "failed": failed})
	events := []ledger.Event{{Kind: "capacity.notify.pushed", Subject: p.Name, Payload: body}}
	switch {
	case err != nil:
		return Result{State: ledger.EffectFailed, Outcome: err.Error(), Events: events}
	case sent == 0 && failed == 0:
		// Nobody asked to be notified: the notice is still in the store, in
		// /v1/diagnostics and in the Settings page's capacity block, and there
		// is nothing to retry.
		return Result{State: ledger.EffectDone, Outcome: "not_subscribed", Events: events}
	case sent == 0:
		return Result{State: ledger.EffectFailed, Outcome: "no push service accepted it", Events: events}
	}
	return Result{State: ledger.EffectDone, Outcome: "pushed", Events: events}
}
