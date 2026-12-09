package projectassistant

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/productcopy"
)

const workerReminderMessagePrefix = "work-child-reminder-"

func (b *BrokerWorkBridge) SyncWorkerReminder(ctx context.Context, d botsvc.WorkerReminder, owner model.AssistantOwner) (pa.WorkLink, string, error) {
	unlock := b.lockProjection(owner.Fence.Key)
	defer unlock()
	r, _, err := b.o.Broker.Ledger.Record(ctx, d.TaskID)
	if err != nil {
		return pa.WorkLink{}, "", err
	}
	if r.AssistantOwner == nil || !sameAssistantOwner(*r.AssistantOwner, owner) {
		return pa.WorkLink{}, "", bridgeFailure(pa.ScopeDenied, "work_snapshot")
	}
	snapshot := orchestrator.AssistantWorkSnapshotOf(r)
	link := snapshot.Link
	x, err := b.o.Repository.Export(ctx, owner.Fence.Key)
	if err != nil {
		return link, "", err
	}
	if x.Conversation.ID != owner.Fence.ConversationID || x.Bot.Project != owner.Fence.Project {
		return link, "", bridgeFailure(pa.ScopeDenied, "work_projection")
	}
	if link.State != pa.WorkExecuting {
		return link, "", nil
	}
	var existing *pa.WorkLink
	for i := range x.WorkLinks {
		if x.WorkLinks[i].ID == link.ID {
			existing = &x.WorkLinks[i]
			break
		}
	}
	if existing != nil && existing.State != pa.WorkExecuting && existing.State != pa.WorkAccepted && existing.State != pa.WorkWaitingForPerson {
		return link, "", nil
	}
	if existing == nil || existing.State != pa.WorkExecuting {
		if err = b.persistExportLink(ctx, x, owner.Fence, link, snapshot.Result, &peerWorkProjection{r.ID, r.AssistantOwner.PeerDispatch, r.CreatedAt.UTC()}); err != nil {
			return link, "", err
		}
		x, err = b.o.Repository.Export(ctx, owner.Fence.Key)
		if err != nil {
			return link, "", err
		}
	}
	id := fmt.Sprintf("%s%s-r%d-%x", workerReminderMessagePrefix, link.TaskID, d.Round, uint8(d.Conditions))
	for _, m := range x.Messages {
		if m.ID == id {
			return link, id, nil
		}
	}
	conversation := x.Conversation
	conversation.LastMessageSeq++
	message := pa.Message{
		ID: id, Fence: link.Fence, TurnID: link.TurnID, Seq: conversation.LastMessageSeq,
		Kind: pa.WorkMessage, At: d.At, Text: workerReminderText(d, link.Title),
		Work: &pa.WorkEvent{TaskID: link.TaskID, Kind: pa.WorkEventReminder, Title: link.Title, Round: d.Round,
			State: link.State, Reminder: workerReminderReason(d), SessionState: string(d.State)},
	}
	_, err = b.commit(ctx, x.Bot, Mutation{
		Command: bridgeCommand(owner.Fence.Key, "bridge-"+id, d), Conversation: &conversation,
		Messages: []pa.Message{message}, Receipt: pa.Receipt{State: pa.EffectDelivered, ResourceID: id},
		Events: []pa.Event{{ID: "worker-reminder", Fence: message.Fence, Kind: pa.MessageCreated, Message: &message}},
	})
	return link, id, err
}

func workerReminderText(d botsvc.WorkerReminder, title string) string {
	copy := func(key string, args map[string]string) string {
		return productcopy.Format(d.Language, "worker_reminder."+key, args)
	}
	stateKey := string(d.State)
	if d.Conditions&model.WorkerUnreportedStuck != 0 {
		stateKey = "stuck"
	} else if d.Conditions&model.WorkerUnreportedEarlyIdle != 0 {
		stateKey = "early_idle"
	}
	if stateKey == "" {
		stateKey = "unknown"
	}
	state := productcopy.Format(d.Language, "root_reminder.state_"+stateKey, nil)
	lines := []string{copy("notice", map[string]string{
		"title": title, "id": d.TaskID, "round": strconv.Itoa(d.Round), "state": state,
	})}
	if d.DeliveryUnknown || d.Conditions&model.WorkerUnreportedDeliveryUnknown != 0 {
		lines = append(lines, copy("delivery_unknown", nil))
	}
	if d.Tail != "" {
		lines = append(lines, copy("tail", map[string]string{"output": d.Tail}))
	}
	return strings.Join(append(lines, copy("action", nil)), "\n")
}

func isWorkerReminder(task, message string) bool {
	return strings.HasPrefix(message, workerReminderMessagePrefix+task+"-")
}

// WakeWorkerReminder queues a host turn under the reminder's own receipt. The
// round's real report keeps its independent review receipt.
func (r *Engine) WakeWorkerReminder(ctx context.Context, link pa.WorkLink, message string, feature pa.FeatureState, source pa.SourceStatus) error {
	return r.wakeWorkCompletion(ctx, link, message, link.TaskID+"/worker-reminder/"+message, feature, source)
}

// workerReminderReason names the condition a person most needs to know.
func workerReminderReason(d botsvc.WorkerReminder) string {
	switch {
	case d.Conditions&model.WorkerUnreportedStuck != 0:
		return "stuck"
	case d.DeliveryUnknown || d.Conditions&model.WorkerUnreportedDeliveryUnknown != 0:
		return "delivery_unknown"
	case d.Conditions&model.WorkerUnreportedEarlyIdle != 0:
		return "early_idle"
	default:
		return "idle"
	}
}
