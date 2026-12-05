package orchestrator

import (
	"context"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

var errRootOpenerUnknown = errors.New("original Bot Root dispatch turn is unavailable")

// ResolveRootOpener repairs pre-existing peer Roots using the dispatch
// command's receipt. New admissions already carry the actor's fence and turn.
func (b *Broker) ResolveRootOpener(ctx context.Context, a RootAssignment) (RootAssignment, error) {
	owner := a.BotOwner
	if owner == nil || owner.Fence.Key == owner.Command.Key {
		return a, nil
	}
	legacyOpener := b.legacyRootOpenerFn()
	if legacyOpener == nil {
		return a, errRootOpenerUnknown
	}
	turn, err := legacyOpener(HostContext(ctx), *owner)
	if err != nil {
		return a, err
	}
	if turn.ID == "" || turn.Fence.Key != owner.Command.Key || turn.Fence.Project != owner.Fence.Project || turn.Fence.ConversationID == "" {
		return a, errRootOpenerUnknown
	}
	return b.updateAssignment(ctx, a.ID, "root_assignment.opener_recovered", func(current *RootAssignment) {
		if current.BotOwner != nil && current.BotOwner.Fence == owner.Fence && current.BotOwner.Command == owner.Command {
			current.BotOwner.Fence, current.BotOwner.TurnID = turn.Fence, turn.ID
		}
	})
}

func rootOpenerEffectError(err error, age time.Duration) effectResult {
	if age >= pa.CompletionWakeRetryWindow {
		return effectResult{state: store.EffectFailed, outcome: "bot_root_opener_unavailable"}
	}
	return effectResult{deferErr: err}
}
