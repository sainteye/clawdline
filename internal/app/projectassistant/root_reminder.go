package projectassistant

import (
	"context"
	"fmt"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/productcopy"
)

const rootReminderMessagePrefix = "work-root-reminder-"

func (b *BrokerWorkBridge) SyncRootReminder(ctx context.Context, d botsvc.RootReminder, owner model.RootBotOwner) (pa.WorkLink, string, error) {
	// An opener recovered from an older receipt may not yet have a projection.
	link, err := b.syncRootOpening(ctx, d.AssignmentID)
	if err != nil {
		return link, "", err
	}
	if link.Fence != owner.Fence || link.TurnID != owner.TurnID {
		return link, "", bridgeFailure(pa.ScopeDenied, "work_snapshot")
	}
	unlock := b.lockProjection(owner.Fence.Key)
	defer unlock()
	x, err := b.o.Repository.Export(ctx, owner.Fence.Key)
	if err != nil {
		return link, "", err
	}
	if x.Conversation.ID != owner.Fence.ConversationID || x.Bot.Project != owner.Fence.Project {
		return link, "", bridgeFailure(pa.ScopeDenied, "work_projection")
	}
	for _, work := range x.WorkLinks {
		if work.ID == link.ID && work.State != pa.WorkExecuting {
			return link, "", nil
		}
	}
	id := fmt.Sprintf("%s%s-%x", rootReminderMessagePrefix, link.TaskID, uint8(d.Conditions))
	for _, m := range x.Messages {
		if m.ID == id {
			return link, id, nil
		}
	}
	conversation := x.Conversation
	conversation.LastMessageSeq++
	message := pa.Message{ID: id, Fence: link.Fence, TurnID: link.TurnID, Seq: conversation.LastMessageSeq,
		Kind: pa.WorkMessage, At: d.At, Text: rootReminderText(d, link.Title),
		Work: &pa.WorkEvent{TaskID: link.TaskID, Kind: pa.WorkEventReminder, Title: link.Title, State: link.State,
			Reminder: rootReminderReason(d.Conditions), SessionState: string(d.State), Commit: d.Commit}}
	_, err = b.commit(ctx, x.Bot, Mutation{Command: bridgeCommand(owner.Fence.Key, "bridge-"+id, d), Conversation: &conversation,
		Messages: []pa.Message{message}, Receipt: pa.Receipt{State: pa.EffectDelivered, ResourceID: id},
		Events: []pa.Event{{ID: "root-reminder", Fence: message.Fence, Kind: pa.MessageCreated, Message: &message}}})
	return link, id, err
}

func rootReminderText(d botsvc.RootReminder, title string) string {
	copy := func(key string, args map[string]string) string {
		return productcopy.Format(d.Language, "root_reminder."+key, args)
	}
	stateKey := string(d.State)
	if d.Conditions&model.RootUnreportedStuck != 0 {
		stateKey = "stuck"
	}
	state := copy("state_"+stateKey, nil)
	lines := []string{copy("notice", map[string]string{"title": title, "id": d.AssignmentID, "state": state})}
	if d.Conditions&model.RootUnreportedLanded != 0 {
		lines = append(lines, copy("landed", map[string]string{"commit": d.Commit}))
	}
	if d.DevVersion != "" {
		lines = append(lines, copy("dev", map[string]string{"version": d.DevVersion}))
	}
	if d.Tail != "" {
		lines = append(lines, copy("tail", map[string]string{"output": d.Tail}))
	}
	return strings.Join(append(lines, copy("action", nil)), "\n")
}

func isRootReminder(task, message string) bool {
	return strings.HasPrefix(message, rootReminderMessagePrefix+task+"-")
}

// WakeRootReminder queues a host turn under the reminder's own receipt. The
// real report still has its usual, independent review receipt.
func (r *Engine) WakeRootReminder(ctx context.Context, link pa.WorkLink, message string, feature pa.FeatureState, source pa.SourceStatus) error {
	return wakeWorkCompletion(ctx, r, link, message, link.TaskID+"/reminder/"+message, feature, source)
}

// rootReminderReason names the strongest condition, in the order its text
// gives them.
func rootReminderReason(c model.RootReminderConditions) string {
	switch {
	case c&model.RootUnreportedLanded != 0:
		return "landed"
	case c&model.RootUnreportedStuck != 0:
		return "stuck"
	default:
		return "idle"
	}
}
