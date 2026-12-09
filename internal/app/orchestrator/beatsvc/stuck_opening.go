package beatsvc

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// OpeningStuckSecondsLimit is how long a Root Assignment may stay at
// accepted or terminal_opened, or a handoff at opening, before the beat
// judges it failed. Registered as capacity.OpeningStuckSeconds.
const OpeningStuckSecondsLimit = 30 * 60

// The reason codes a stuck opening is failed with; each is also the suffix of
// the event recorded with it.
const (
	ReasonTerminalOpenTimeout = "terminal_open_timeout"
	ReasonHandoffOpenTimeout  = "handoff_open_timeout"
)

const (
	assignmentLaunchUnknownFailure = ReasonTerminalOpenTimeout + ": there is no terminal receipt for the accepted Root"
	terminalOpenTimeoutFailure     = ReasonTerminalOpenTimeout + ": the terminal was opened and the Feature Root was " +
		"never briefed; nothing changed for 30 minutes, so the opening is over"
	handoffOpenTimeoutFailure = ReasonHandoffOpenTimeout + ": the receiver was never given the handoff line; " +
		"nothing changed for 30 minutes, so the opening is over"
)

// stuckOpening answers whether a row last changed at updated has been left
// longer than the limit.
func (b *Service) stuckOpening(updated time.Time) bool {
	return b.tasks.Now().Sub(updated) > OpeningStuckSecondsLimit*time.Second
}

// FailStuckOpenings is the beat's look at both states. It answers how many
// rows it failed.
func (b *Service) FailStuckOpenings(ctx context.Context) int {
	return b.failStuckAssignments(ctx) + b.failStuckHandoffs(ctx)
}

func (b *Service) failStuckAssignments(ctx context.Context) int {
	return b.failStuckAssignmentsIn(ctx, model.AssignmentAccepted, assignmentLaunchUnknownFailure) +
		b.failStuckAssignmentsIn(ctx, model.AssignmentTerminalOpened, terminalOpenTimeoutFailure)
}

func (b *Service) failStuckAssignmentsIn(ctx context.Context, state, reason string) int {
	rows, err := b.tasks.Store.Handovers.ListOpenedIn(ctx, ledger.TableRootAssignments, state, brokerstate.AssignmentListLimit)
	if err != nil {
		return 0
	}
	failed := 0
	for _, o := range rows {
		if !b.stuckOpening(o.UpdatedAt) {
			continue
		}
		var out model.RootAssignment
		changed := false
		_, err := b.tasks.Store.Handovers.UpdateOpened(ctx, ledger.TableRootAssignments, o.ID, func(cur ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
			var a model.RootAssignment
			if cur.State != state || !b.stuckOpening(cur.UpdatedAt) ||
				json.Unmarshal(cur.Record, &a) != nil || a.State != state {
				return nil, nil, nil
			}
			a.State, a.Failure = model.AssignmentFailed, reason
			out, changed = a, true
			body, _ := json.Marshal(a)
			payload, _ := json.Marshal(map[string]any{"root_assignment": a.ID, "state": a.State,
				"reason": ReasonTerminalOpenTimeout})
			return &ledger.Opened{ID: cur.ID, State: a.State, Record: body, CreatedAt: cur.CreatedAt, UpdatedAt: b.tasks.Now()},
				[]ledger.Event{{Kind: "root_assignment." + ReasonTerminalOpenTimeout, Subject: a.ID, Payload: payload}}, nil
		})
		if err != nil || !changed {
			continue
		}
		failed++
		if out.BotOwner != nil && b.bots != nil {
			if rootChanged := b.bots.RootChangedSink(); rootChanged != nil {
				_ = rootChanged(ctx, out.ID)
			}
		}
		if b.tasks.Outbox.RootAssignmentSettled != nil {
			b.tasks.Outbox.RootAssignmentSettled(ctx, out)
		}
	}
	return failed
}

func (b *Service) failStuckHandoffs(ctx context.Context) int {
	rows, err := b.tasks.Store.Handovers.ListOpenedIn(ctx, ledger.TableHandoffs, brokerstate.HandoffOpening, brokerstate.HandoffListLimit)
	if err != nil {
		return 0
	}
	failed := 0
	for _, o := range rows {
		if !b.stuckOpening(o.UpdatedAt) {
			continue
		}
		var out brokerstate.Handoff
		changed := false
		_, err := b.tasks.Store.Handovers.UpdateOpened(ctx, ledger.TableHandoffs, o.ID, func(cur ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
			h, derr := brokerstate.DecodeHandoff(cur)
			if cur.State != brokerstate.HandoffOpening || !b.stuckOpening(cur.UpdatedAt) || derr != nil || h.State != brokerstate.HandoffOpening {
				return nil, nil, nil
			}
			// spawn_failed is the handoff's one failed state on the wire: the
			// receiver was not given the line.
			h.State, h.Failure = brokerstate.HandoffSpawnFailed, handoffOpenTimeoutFailure
			out, changed = h, true
			body, _ := json.Marshal(h)
			payload, _ := json.Marshal(map[string]any{"handoff": h.ID, "state": h.State,
				"reason": ReasonHandoffOpenTimeout})
			return &ledger.Opened{ID: cur.ID, State: h.State, Record: body, CreatedAt: cur.CreatedAt, UpdatedAt: b.tasks.Now()},
				[]ledger.Event{{Kind: "handoff." + ReasonHandoffOpenTimeout, Subject: h.ID, Payload: payload}}, nil
		})
		if err != nil || !changed {
			continue
		}
		failed++
		// The sender was never told how its handoff went; it is now.
		if out.Receipt == "" {
			b.coordination.HandoffReceipt(ctx, out)
		}
	}
	return failed
}
