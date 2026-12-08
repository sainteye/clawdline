package botsvc

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"

	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/productcopy"
)

const EffectBotDecisionPush = "bot.decision.push"

// EffectBotDecisionRetract quietly replaces a decision's notification once the
// question is answered, withdrawn or written past, so the lock screen stops
// asking for something nobody needs any more.
const EffectBotDecisionRetract = "bot.decision.retract"

type BotDecisionPush struct {
	Machine      string `json:"machine"`
	Bot          string `json:"bot"`
	Conversation string `json:"conversation"`
	Permission   string `json:"permission"`
	Name         string `json:"name"`
	Summary      string `json:"summary,omitempty"`
	Tag          string `json:"tag"`
}

// BotDecisionTag is the push tag, and so the push topic, of one waiting
// decision: a later notification about the same question replaces it.
func BotDecisionTag(machine, bot, permission string) string {
	return "bot-decision-" + machine + "-" + bot + "-" + permission
}

// BotDecisionIntent is called inside the Bot commit that first records a
// pending permission or ask_person question, never after it. The store calls
// it only on the transition into pending, so a replayed receipt, a later
// commit of the same offer and a daemon restart cannot enqueue a second push.
//
// The store also calls it for the commit that moves an offer out of pending;
// that records a retraction, which sends only if the push was sent.
func BotDecisionIntent(ctx context.Context, store EffectAppender, tx *sql.Tx, bot pa.Bot, conversation string, offer pa.PermissionOffer, previewRunes int) error {
	if offer.ID == "" || conversation == "" {
		return nil
	}
	// Memory proposals can wait in the Bot's memory panel. Still retract a
	// notification that may have been sent by an earlier daemon.
	if offer.State == pa.PermissionPending && offer.Decision != nil && offer.Decision.Memory != "" {
		return nil
	}
	kind := EffectBotDecisionPush
	if offer.State != pa.PermissionPending {
		kind = EffectBotDecisionRetract
	}
	p := BotDecisionPush{Machine: bot.Key.MachineID, Bot: bot.Key.BotID, Conversation: conversation, Permission: offer.ID,
		Name: bot.Name, Tag: BotDecisionTag(bot.Key.MachineID, bot.Key.BotID, offer.ID)}
	if offer.Decision != nil && kind == EffectBotDecisionPush {
		p.Summary = BotDecisionSummary(offer.Decision.Question, previewRunes)
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return store.AppendEffectTx(ctx, tx, ledger.Effect{Kind: kind, Subject: p.Tag, Payload: payload})
}

var (
	decisionSecretWord = regexp.MustCompile(`(?i)\b(?:sk|pk|ghp|gho|xox[abp]|glpat)[-_][A-Za-z0-9_-]{6,}|\b[A-Za-z0-9+/_=-]{24,}\b|\b[0-9a-f]{16,}\b`)
	decisionPathWord   = regexp.MustCompile(`(?:~|\.{1,2})?/[^\s/]+(?:/[^\s]*)?|[A-Za-z]:\\[^\s]*`)
	decisionSecretKV   = regexp.MustCompile(`(?i)\b(token|secret|password|passwd|api[_-]?key|authorization|bearer)\b\s*[:=]?\s*\S+`)
)

// BotDecisionSummary is the first line of the question with anything shaped
// like a credential or a filesystem path taken out, cut to the push bound.
func BotDecisionSummary(question string, previewRunes int) string {
	line, _, _ := strings.Cut(strings.TrimSpace(question), "\n")
	return botPushPreview(plainMarkdownLine(line), previewRunes)
}

// botPushPreview applies the lock-screen redaction and length bound to both
// question and message previews.
func botPushPreview(line string, previewRunes int) string {
	line = decisionSecretKV.ReplaceAllString(line, "$1 …")
	line = decisionSecretWord.ReplaceAllString(line, "…")
	line = decisionPathWord.ReplaceAllString(line, "…")
	line = strings.Join(strings.Fields(line), " ")
	if utf8.RuneCountInString(line) > previewRunes {
		r := []rune(line)
		line = strings.TrimSpace(string(r[:previewRunes-1])) + "…"
	}
	return line
}

func (b *Service[R]) RunBotDecisionPush(ctx context.Context, delivery PushDelivery, e ledger.Effect, now func() time.Time) outboxsvc.Result {
	var p BotDecisionPush
	if json.Unmarshal(e.Payload, &p) != nil || p.Bot == "" || p.Conversation == "" || p.Permission == "" || p.Tag == "" || p.Name == "" {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "the effect carries no waiting Bot decision"}
	}
	if !delivery.enabled("push_on_waiting") {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "disabled_by_user"}
	}
	// The question may have been answered, withdrawn or expired between the
	// commit and this run; a push about a closed question is noise.
	if read := b.PermissionReader(delivery.Port); read != nil {
		offer, err := read(ctx, pa.BotKey{MachineID: p.Machine, BotID: p.Bot}, p.Permission)
		if err == nil && offer.Decision != nil && offer.Decision.Memory != "" {
			return outboxsvc.Result{State: ledger.EffectDone, Outcome: "memory_panel"}
		}
		if err == nil && (offer.State != pa.PermissionPending || !offer.ExpiresAt.IsZero() && !now().Before(offer.ExpiresAt)) {
			return outboxsvc.Result{State: ledger.EffectDone, Outcome: "already_closed"}
		}
	}
	if !delivery.canPush() {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "this daemon cannot push"}
	}
	language := delivery.Language()
	title := productcopy.Format(language, "bot.decision.title", map[string]string{"name": p.Name})
	body := productcopy.Format(language, "bot.decision.permission", map[string]string{"name": p.Name})
	if p.Summary != "" {
		body = productcopy.Format(language, "bot.decision.body", map[string]string{"question": p.Summary})
	}
	dest := outboxsvc.PushDestination{Bot: p.Bot, Conversation: p.Conversation, Permission: p.Permission}
	sent, failed, err := delivery.Port.Send(ctx, title, body, "", p.Tag, dest)
	result, _ := json.Marshal(map[string]any{"effect": e.ID, "bot": p.Bot, "permission": p.Permission, "sent": sent, "failed": failed})
	events := []ledger.Event{{Kind: "bot.decision.pushed", Subject: e.Subject, Payload: result}}
	switch {
	case err != nil:
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: err.Error(), Events: events}
	case sent == 0 && failed == 0:
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "not_subscribed", Events: events}
	case sent == 0:
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "no push service accepted it", Events: events}
	default:
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "pushed", Events: events}
	}
}

// HoldBotDecisionPush is whether a pending decision push should wait for the
// next beat because a console reports its chat on screen. A wrong "on screen"
// (a tab left open on a desk) delays the push by at most
// the configured hold duration; it never drops it.
func (b *Service[R]) HoldBotDecisionPush(e ledger.Effect, clock func() time.Time, maxHold time.Duration) bool {
	if b == nil || e.Kind != EffectBotDecisionPush || e.State != ledger.EffectPending || b.BotPresence == nil {
		return false
	}
	var p BotDecisionPush
	if json.Unmarshal(e.Payload, &p) != nil {
		return false
	}
	now := clock()
	if !e.CreatedAt.IsZero() && now.Sub(e.CreatedAt) >= maxHold {
		return false
	}
	return b.BotPresence.Viewing(p.Bot, p.Conversation, now)
}

func RunBotDecisionRetract(ctx context.Context, delivery PushDelivery, outbox EffectReader, e ledger.Effect) outboxsvc.Result {
	var p BotDecisionPush
	if json.Unmarshal(e.Payload, &p) != nil || p.Bot == "" || p.Conversation == "" || p.Permission == "" || p.Tag == "" || p.Name == "" {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "the effect carries no closed Bot decision"}
	}
	// Only a notification that reached a push service has anything to
	// replace; a held, muted or unsubscribed push showed nothing.
	if outbox == nil {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: outboxsvc.ErrOutboxStoreUnavailable.Error()}
	}
	pushes, err := outbox.Effects(ctx, EffectBotDecisionPush, p.Tag)
	if err != nil {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: err.Error()}
	}
	shown := false
	for _, push := range pushes {
		shown = shown || push.Outcome == "pushed" || push.State == ledger.EffectStarted || push.State == ledger.EffectUnknown
	}
	if !shown {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "never_pushed"}
	}
	if !delivery.canPush() {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "this daemon cannot push"}
	}
	language := delivery.Language()
	title := productcopy.Format(language, "bot.decision.closed.title", map[string]string{"name": p.Name})
	body := productcopy.Format(language, "bot.decision.closed.body", nil)
	dest := outboxsvc.PushDestination{Bot: p.Bot, Conversation: p.Conversation, Quiet: true}
	sent, failed, err := delivery.Port.Send(ctx, title, body, "", p.Tag, dest)
	result, _ := json.Marshal(map[string]any{"effect": e.ID, "bot": p.Bot, "permission": p.Permission, "sent": sent, "failed": failed})
	events := []ledger.Event{{Kind: "bot.decision.retracted", Subject: e.Subject, Payload: result}}
	switch {
	case err != nil:
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: err.Error(), Events: events}
	case sent == 0 && failed == 0:
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "not_subscribed", Events: events}
	case sent == 0:
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "no push service accepted it", Events: events}
	default:
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "retracted", Events: events}
	}
}
