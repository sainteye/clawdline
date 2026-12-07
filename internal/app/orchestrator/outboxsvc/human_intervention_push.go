package outboxsvc

import (
	"context"
	"encoding/json"

	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// EffectHumanInterventionPush is the notification owed by an agent-authored
// note that the person did not explicitly request.
const EffectHumanInterventionPush = "human.intervention.push"

type HumanInterventionPush struct {
	NoteID   string `json:"note_id"`
	Terminal string `json:"terminal"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Tag      string `json:"tag"`
}

func (s *Service[R]) RunHumanInterventionPush(ctx context.Context, e ledger.Effect) Result {
	var p HumanInterventionPush
	if err := json.Unmarshal(e.Payload, &p); err != nil || p.NoteID == "" || p.NoteID != e.Subject ||
		p.Terminal == "" || p.Title == "" || p.Body == "" {
		return Result{State: ledger.EffectFailed, Outcome: "the effect carries no note notification"}
	}
	if !s.NotifyEnabled() {
		return Result{State: ledger.EffectDone, Outcome: "agent_notify_disabled"}
	}
	if !s.CanPush() {
		return Result{State: ledger.EffectFailed, Outcome: "this daemon cannot push"}
	}
	sent, failed, err := s.SendPush(ctx, p.Title, p.Body, p.Terminal, p.Tag, PushDestination{})
	body, _ := json.Marshal(map[string]any{"effect": e.ID, "terminal": p.Terminal, "sent": sent, "failed": failed})
	events := []ledger.Event{{Kind: "human.intervention.pushed", Subject: p.NoteID, Payload: body}}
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
