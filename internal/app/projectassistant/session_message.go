package projectassistant

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// SessionMessage names a sender resolved from the machine's live Session
// inventory. Its label is for display. Its conversation ID is for receipts;
// with the terminal ID it also lets a reader open the sender.
type SessionMessage struct {
	ConversationID string
	TerminalID     string
	Assistant      string
	Label          string
	Text           string
}

// SubmitSessionMessage queues text in a Bot's main chat with host-notice
// authority. The same sender, Bot and key can admit only one turn.
func (r *Engine) SubmitSessionMessage(ctx context.Context, key pa.BotKey, project pa.ProjectScope, id string, message SessionMessage, feature pa.FeatureState, source pa.SourceStatus) (pa.Receipt, error) {
	if err := pa.ValidateMessage(message.Text); err != nil {
		return pa.Receipt{}, err
	}
	bot, err := r.o.Repository.Bot(ctx, key)
	if err != nil {
		return pa.Receipt{}, err
	}
	if bot.Hidden || bot.Project != project {
		return pa.Receipt{}, runtimeFailure(pa.NotFound, "recipient_bot")
	}
	c, err := r.o.Repository.Conversation(ctx, key, bot.ConversationID)
	if err != nil {
		return pa.Receipt{}, err
	}
	identity, _ := json.Marshal([3]string{message.Assistant, message.ConversationID, id})
	command := runtimeCommand(key, pa.SendOperation, fmt.Sprintf("session-message-%x", sha256.Sum256(identity)), [2]string{project.CanonicalID, message.Text})
	// The chat keeps the Session's own words and its sender apart; the Bot
	// receives both through pa.PromptText when the turn starts.
	sender := &pa.SessionRelay{Label: message.Label, Assistant: message.Assistant, ConversationID: message.ConversationID, TerminalID: message.TerminalID}
	return r.Submit(ctx, Submission{
		Command: command, Feature: feature, Source: source, Notice: true, SessionRelay: sender,
		Message: pa.SendMessage{Fence: currentFence(bot, c), Text: message.Text},
	})
}
