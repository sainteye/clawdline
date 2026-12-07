package outboxsvc

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/sainteye/clawdline/internal/domain/ledger"

	"github.com/sainteye/clawdline/internal/productcopy"
)

const EffectDeadLetterPush = "notice.dead_letter.push"

type DeadLetterEffect struct {
	Notice   string `json:"notice"`
	Attempts int    `json:"attempts"`
	// The producer must fix Language when it records the dead-letter intent.
	// Old effects without it keep their original Traditional Chinese copy;
	// the sender never re-reads a preference.
	Language string `json:"language,omitempty"`
	// Reason is the notice's last error code as the move that gave up read it.
	// Empty on an effect recorded before this field existed, which reads as the
	// only reason there was then: nobody acknowledged it.
	Reason string `json:"reason,omitempty"`
}

// heldReason is a hold code's legacy sentence for the push, or empty for a
// code that is not a hold.
func HeldReason(code string) string {
	return HeldReasonLanguage("zh-Hant", code)
}

func HeldReasonLanguage(language, code string) string {
	key := ""
	switch code {
	case HoldComposer.Code:
		key = "dead.reason.composer"
	case HoldChoosing.Code:
		key = "dead.reason.choosing"
	case holdLane.Code:
		key = "dead.reason.lane"
	case holdQueued.Code:
		key = "dead.reason.queued"
	}
	if key == "" {
		return ""
	}
	return productcopy.Format(language, key, nil)
}

// DeadLetterText renders the localized content of a dead-letter push.
func DeadLetterText(language, title, state string, attempts int, reason string) (string, string) {
	values := map[string]string{"title": title, "state": state, "attempts": fmt.Sprint(attempts)}
	body := productcopy.Format(language, "dead.body", values)
	if why := HeldReasonLanguage(language, reason); why != "" {
		values["reason"] = why
		body = productcopy.Format(language, "dead.held", values)
	}
	return productcopy.Format(language, "dead.title", nil), body
}

// DeadLetterTask is the subject projected from the task ledger.
type DeadLetterTask struct {
	ID, Title, State, RootTerminalID string
}

// RunDeadLetterPush sends the one push a dead letter owes.
func (s *Service[R]) RunDeadLetterPush(ctx context.Context, load func(context.Context, string) (DeadLetterTask, error), e ledger.Effect) Result {
	if !s.PushEnabled("push_on_dead_letter", true) {
		return Result{State: ledger.EffectDone, Outcome: "disabled_by_user"}
	}
	var d DeadLetterEffect
	_ = json.Unmarshal(e.Payload, &d)
	r, err := load(ctx, e.Subject)
	if err != nil {
		return Result{State: ledger.EffectFailed, Outcome: "task unreadable: " + err.Error()}
	}
	if !s.CanPush() {
		return Result{State: ledger.EffectFailed, Outcome: "this daemon cannot push"}
	}
	title := r.Title
	if title == "" {
		title = r.ID
	}
	language := d.Language
	if language == "" {
		language = "zh-Hant" // Effect recorded before language was persisted.
	}
	pushTitle, said := DeadLetterText(language, title, string(r.State), d.Attempts, d.Reason)
	sent, failed, err := s.SendPush(ctx, pushTitle, said, r.RootTerminalID, "dead-letter-"+r.ID, PushDestination{})
	body, _ := json.Marshal(map[string]any{"task": r.ID, "notice": d.Notice, "sent": sent, "failed": failed})
	events := []ledger.Event{{Kind: "task.completion.dead_letter.pushed", Subject: r.ID, Payload: body}}
	switch {
	case err != nil:
		return Result{State: ledger.EffectFailed, Outcome: err.Error(), Events: events}
	case sent == 0 && failed == 0:
		// Nobody asked to be notified. There is nothing to retry: the dead
		// letter is still counted in /v1/diagnostics and listed by
		// /v1/orchestrator/completions.
		return Result{State: ledger.EffectDone, Outcome: "not_subscribed", Events: events}
	case sent == 0:
		return Result{State: ledger.EffectFailed, Outcome: "no push service accepted it", Events: events}
	}
	return Result{State: ledger.EffectDone, Outcome: "pushed", Events: events}
}
