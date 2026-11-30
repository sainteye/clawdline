package projectassistant

import (
	"context"
	"errors"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// commitSteerStartLocked makes the steer durable before any native call:
// the queued turn is marked steering under this attempt's own receipt. A
// lost commit response settles just this attempt as not sent. The caller
// holds a.mu and has reserved a settlement slot.
func (r *Engine) commitSteerStartLocked(ctx context.Context, a *runtimeActor, bot pa.Bot, command pa.Command, t pa.Turn) (pa.Turn, string, error) {
	t, err := t.StartSteer()
	if err != nil {
		r.clearSteeringSettlement(a)
		return t, "", err
	}
	started := r.command(a.key, pa.SendNowOperation, "runtime-steer-start", command)
	// A refused steer leaves no receipt under the person's command, so the
	// same press can come again; each attempt's own records are its own.
	attempt := r.o.ID()
	started.IdempotencyKey += "-" + started.ContentHash + "-" + attempt
	if _, err := r.mutate(ctx, bot, Mutation{Command: started, Turn: &t,
		Receipt: pa.Receipt{State: pa.EffectExecuting, ResourceID: t.ID},
		Events:  []pa.Event{{Fence: t.Fence, Kind: pa.TurnUpdated, Turn: &t}}}); err != nil {
		// A lost commit response can leave a steering flag even though the
		// native request was never attempted. Clear only this attempt's intent.
		result := r.steeringRefusal(command, t, attempt, pa.SteerFallbackNotSent)
		result.start = &started
		r.saveSteeringSettlement(a, result)
		settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.o.Limits.CleanupTimeout)
		_, settleErr := r.settleSteeringLocked(settleCtx, a)
		cancel()
		r.kickLocked(a)
		return t, "", errors.Join(err, settleErr)
	}
	return t, attempt, nil
}
