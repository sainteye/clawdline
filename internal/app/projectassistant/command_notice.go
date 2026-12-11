package projectassistant

import (
	"context"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/productcopy"
)

const (
	stoppedCommandNotice      = "native_command_no_exit"
	nativeCommandNoticePrefix = "native-command-"
)

// IsCommandNoticeID distinguishes an owned chat notice from a native shell ID.
func IsCommandNoticeID(id string) bool {
	return strings.HasPrefix(id, nativeCommandNoticePrefix)
}

// reportUnfinishedCommands runs after the provider closes. A successful exit
// may have landed while closing, so only report a missing exit receipt from
// this execution. The notice also covers cleanup whose success is uncertain.
func (ar *attemptRunner) reportUnfinishedCommands(turn pa.Turn, source CommandSource, sentAt time.Time) {
	o := *ar.o
	ctx, cancel := context.WithTimeout(context.Background(), o.Limits.CleanupTimeout)
	defer cancel()
	var messages []pa.Message
	var events []pa.Event
	ids := make(map[string]bool)
	for _, c := range o.Commands.UnfinishedCommands(ctx, source, sentAt) {
		if c.Started.IsZero() || c.Started.Before(sentAt) || c.ExitCode != nil || ids[c.ID] {
			continue
		}
		ids[c.ID] = true
		msg := pa.Message{
			ID: nativeCommandNoticePrefix + turn.Fence.BindingID + "-" + c.ID, Fence: turn.Fence,
			TurnID: turn.ID, Kind: pa.NoticeMessage, At: o.Clock(), Notice: &pa.NoticeRef{Key: stoppedCommandNotice, CommandID: c.ID},
			Text: unfinishedCommandText(c, replyLanguage(o)),
		}
		messages = append(messages, msg)
		events = append(events, pa.Event{Fence: turn.Fence, Kind: pa.MessageCreated, Message: &msg})
	}
	if len(messages) == 0 {
		return
	}
	id := "native-commands-" + turn.Fence.BindingID
	for {
		err := ar.commitCommandNotices(ctx, turn, id, messages, events)
		if collaborationAggregateConflict(err) && ctx.Err() == nil {
			continue
		}
		if err != nil && pa.Code(err) != pa.Revoked {
			log.Printf("project assistant: background command notice was not recorded: %s", pa.Code(err))
		}
		return
	}
}

func (ar *attemptRunner) commitCommandNotices(ctx context.Context, turn pa.Turn, id string, messages []pa.Message, events []pa.Event) error {
	o := *ar.o
	bot, err := o.Repository.Bot(ctx, turn.Fence.Key)
	if err != nil {
		return err
	}
	conversation, err := o.Repository.Conversation(ctx, bot.Key, bot.ConversationID)
	if err != nil {
		return err
	}
	if err := pa.CheckFence(turn.Fence, currentFence(bot, conversation)); err != nil {
		return err
	}
	_, err = mutateBot(ctx, o, bot, Mutation{
		Command:      runtimeCommand(bot.Key, pa.SendOperation, id, turn.Fence),
		Conversation: &conversation, Messages: slices.Clone(messages), Events: slices.Clone(events),
		Receipt: pa.Receipt{State: pa.EffectDelivered, ResourceID: turn.ID},
	})
	return err
}

func unfinishedCommandText(c BotCommand, language string) string {
	return productcopy.Format(language, "bot.command.no_exit", map[string]string{
		"id": c.ID, "updated": c.At.UTC().Format(time.RFC3339),
	})
}

// The old process has no live model to receive this notice. Include the
// previous execution's recorded outcomes in the next ordinary chat prompt.
func previousCommandNotice(s *attemptStart, memory pa.MemoryRevision) string {
	if !mainChatTurn(s.turn) {
		return ""
	}
	var seenSince time.Time
	for _, turn := range s.export.Turns {
		if turn.ID != s.turn.ID && mainChatTurn(turn) && turn.State == pa.TurnSucceeded &&
			turn.StartedAt != nil && turn.StartedAt.After(seenSince) {
			seenSince = *turn.StartedAt
		}
	}
	var notes []string
	for _, m := range slices.Backward(s.export.Messages) {
		if m.Kind != pa.NoticeMessage || m.Notice == nil || m.Notice.Key != stoppedCommandNotice ||
			m.Notice.CommandID == "" || m.At.Before(seenSince) || m.Seq <= s.export.Conversation.SessionResetAfter {
			continue
		}
		if quote, err := resolvePromptQuote(s.export, m.ID, s.turn.Fence, memory); err == nil && quote != nil {
			notes = append(notes, m.Notice.CommandID)
			if len(notes) == capacity.MaximumBotContinuationMessages {
				break
			}
		}
	}
	slices.Reverse(notes)
	if len(notes) == 0 {
		return ""
	}
	return "Clawdline recorded no exit status after the turns closed for these background command IDs: " +
		strings.Join(notes, ", ") + ". Check the original command logs and any partial effects before retrying.\n\n"
}
