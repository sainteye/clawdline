package botsvc

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"

	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/productcopy"
)

// EffectBotCompletedPush tells the person about one Bot message addressed to
// them: the reply to their own message, or a notify_person message. The kind
// keeps its earlier name so queued effects stay in one outbox lane.
const EffectBotCompletedPush = "bot.completed.push"

type BotMessagePush struct {
	Bot          string `json:"bot"`
	Conversation string `json:"conversation"`
	Turn         string `json:"turn,omitempty"`
	// Message is the message the tap opens the chat at; an effect without
	// one was queued for a plain completion before pushes followed unread.
	Message string `json:"message,omitempty"`
	Seq     int64  `json:"seq,omitempty"`
	Name    string `json:"name"`
	Preview string `json:"preview,omitempty"`
	Tag     string `json:"tag"`
}

// BotMessageTag is the push tag of one Bot message addressed to the person.
func BotMessageTag(machine, bot, message string) string {
	return "bot-message-" + machine + "-" + bot + "-" + message
}

// BotPersonMessageIntent is called inside the Bot commit that first records a
// message addressed to the person (pa.CountsAsUnread), never after it. The
// store calls it once per such message, so a replayed receipt cannot enqueue
// a second push. A routine, a request from another Bot, a background helper
// or a work result reaches here only through notify_person.
func BotPersonMessageIntent(ctx context.Context, store EffectAppender, tx *sql.Tx, bot pa.Bot, msg pa.Message, reply bool, previewRunes int) error {
	if bot.Notify == "off" || bot.Hidden || msg.ID == "" || msg.Fence.ConversationID == "" || !pa.CountsAsUnread(msg, bot.Key) {
		return nil
	}
	preview := BotDecisionSummary
	if reply {
		preview = BotReplyPushPreview
	}
	p := BotMessagePush{Bot: bot.Key.BotID, Conversation: msg.Fence.ConversationID, Turn: msg.TurnID, Message: msg.ID, Seq: msg.Seq,
		Name: bot.Name, Preview: preview(msg.Text, previewRunes), Tag: BotMessageTag(bot.Key.MachineID, bot.Key.BotID, msg.ID)}
	payload, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return store.AppendEffectTx(ctx, tx, ledger.Effect{Kind: EffectBotCompletedPush, Subject: p.Tag, Payload: payload})
}

var botReplyListMarker = regexp.MustCompile(`^(?:[-+*•]|[0-9]+[.)])[ 	]+`)

// BotReplyPushPreview keeps a short opening intact and fills in a lead-in
// ending in a colon with the paragraph or list it introduces.
func BotReplyPushPreview(text string, previewRunes int) string {
	lead, rest, _ := strings.Cut(strings.TrimSpace(text), "\n")
	lead = plainMarkdownLine(lead)
	separator := " "
	switch {
	case strings.HasSuffix(lead, "："):
		separator = ""
	case !strings.HasSuffix(lead, ":"):
		return botPushPreview(lead, previewRunes)
	}

	var preview strings.Builder
	preview.WriteString(lead)
	inList := false
	for line := range strings.SplitSeq(strings.TrimSpace(rest), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			break
		}
		item := botReplyListMarker.ReplaceAllString(line, "")
		listed := item != line
		if inList && !listed {
			break
		}
		preview.WriteString(separator)
		preview.WriteString(plainMarkdownLine(item))
		if !listed {
			break
		}
		inList = true
		separator = " · "
	}
	if preview.Len() == len(lead) {
		return botPushPreview(strings.TrimRight(lead, ":："), previewRunes)
	}
	return botPushPreview(preview.String(), previewRunes)
}

var (
	markdownLink       = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	markdownCode       = regexp.MustCompile("`+([^`]*)`+")
	markdownLineMarker = regexp.MustCompile(`^(?:#{1,6}[ \t]+|>[ \t]*)+`)
	markdownStarEm     = regexp.MustCompile(`(^|[\s\p{P}])\*(\S|\S[^*]*\S)\*`)
	markdownUnderEm    = regexp.MustCompile(`(^|[\s\p{P}])_(\S|\S[^_]*\S)_($|[\s\p{P}])`)
	markdownRun        = regexp.MustCompile(`\*{2,}|_{2,}|~~`)
)

// plainMarkdownLine turns one line of a Bot's Markdown into the plain text a
// lock screen shows: a notification renders no emphasis, links or headings,
// so their markers would appear as literal asterisks and brackets. Single
// underscores inside a word, as in snake_case, are kept.
func plainMarkdownLine(line string) string {
	line = strings.TrimSpace(line)
	line = markdownLineMarker.ReplaceAllString(line, "")
	line = markdownLink.ReplaceAllString(line, "$1")
	line = markdownCode.ReplaceAllString(line, "$1")
	line = markdownRun.ReplaceAllString(line, "")
	line = markdownStarEm.ReplaceAllString(line, "$1$2")
	line = markdownUnderEm.ReplaceAllString(line, "$1$2$3")
	return strings.Join(strings.Fields(line), " ")
}

func RunBotCompletedPush(ctx context.Context, delivery PushDelivery, e ledger.Effect) outboxsvc.Result {
	var p BotMessagePush
	if json.Unmarshal(e.Payload, &p) != nil || p.Bot == "" || p.Conversation == "" || p.Tag == "" || p.Name == "" {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "the effect carries no Bot message"}
	}
	if p.Message == "" {
		// Queued by an earlier build for a completion that named no message:
		// the person may find nothing new where it leads.
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "superseded_no_message"}
	}
	if !delivery.enabled("push_on_bot_done") {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "disabled_by_user"}
	}
	if !delivery.canPush() {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "this daemon cannot push"}
	}
	language := delivery.Language()
	title := productcopy.Format(language, "bot.message.title", map[string]string{"name": p.Name})
	body := productcopy.Format(language, "bot.message.empty", map[string]string{"name": p.Name})
	if p.Preview != "" {
		body = productcopy.Format(language, "bot.message.body", map[string]string{"preview": p.Preview})
	}
	dest := outboxsvc.PushDestination{Bot: p.Bot, Conversation: p.Conversation, Message: p.Message}
	sent, failed, err := delivery.Port.Send(ctx, title, body, "", p.Tag, dest)
	result, _ := json.Marshal(map[string]any{"effect": e.ID, "bot": p.Bot, "turn": p.Turn, "message": p.Message, "sent": sent, "failed": failed})
	events := []ledger.Event{{Kind: "bot.completed.pushed", Subject: e.Subject, Payload: result}}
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
