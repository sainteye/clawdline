package botsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// OwnsWork reports whether the verified actor may read, message or
// close work this owner dispatched. Ordinary work is reachable by any Bot in
// the same Project on the same machine; peer-origin work is scoped strictly to
// the Bot that dispatched it (its main chat and, when dispatched from a private
// thread worker, that worker). Another Project or another machine never may.
func (b *Service[R]) OwnsWork(ctx context.Context, owner *model.AssistantOwner, actor pa.AssistantExecutionActor) bool {
	if owner == nil {
		return false
	}
	peer := owner.IsPeerOrigin()
	if !peer && owner.TurnID != "" {
		peer = b.IsPeerOriginTurn(ctx, owner.Fence.Key, owner.TurnID)
	}
	return ownsAssistantWorkWithPeer(owner, actor, peer)
}

func ownsAssistantWorkWithPeer(owner *model.AssistantOwner, actor pa.AssistantExecutionActor, peer bool) bool {
	if owner == nil {
		return false
	}
	o, a := owner.Fence, actor.Fence
	if o.Key.MachineID == "" || o.Key.MachineID != a.Key.MachineID || o.Project != a.Project {
		return false
	}
	if peer {
		return a.Key == o.Key || (owner.Command.Key.BotID != "" && a.Key == owner.Command.Key)
	}
	return true
}

func RootAssistantOwner(owner *model.RootBotOwner) *model.AssistantOwner {
	if owner == nil {
		return nil
	}
	return &model.AssistantOwner{
		Fence:        owner.Fence,
		BotName:      owner.BotName,
		TurnID:       owner.TurnID,
		Command:      owner.Command,
		PeerDispatch: owner.PeerDispatch,
		PeerOrigin:   owner.PeerOrigin,
	}
}

// OwnsCancel restricts destructive work cancellation to the exact
// owning BotKey on the same machine and Project (matching CLI cancel rules).
func OwnsCancel(owner *model.AssistantOwner, actor pa.AssistantExecutionActor) bool {
	if owner == nil {
		return false
	}
	o, a := owner.Fence, actor.Fence
	return o.Key.MachineID != "" && o.Key == a.Key && o.Project == a.Project
}
