package orchestrator

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// A Root Assignment left at `accepted` or `terminal_opened`, or a handoff left at
// `opening`, can be in an active opening attempt. A daemon which stops
// during the attempt can leave the row in place with no worker to advance it.
// The beat fails rows unchanged for OpeningStuckSecondsLimit, checking state
// and age again inside the write so a row that advanced is preserved.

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
func (b *Broker) stuckOpening(updated time.Time) bool {
	return b.now().Sub(updated) > OpeningStuckSecondsLimit*time.Second
}

// failStuckOpenings is the beat's look at both states. It answers how many
// rows it failed.
func (b *Broker) failStuckOpenings(ctx context.Context) int {
	return b.failStuckAssignments(ctx) + b.failStuckHandoffs(ctx)
}

func (b *Broker) failStuckAssignments(ctx context.Context) int {
	return b.failStuckAssignmentsIn(ctx, AssignmentAccepted, assignmentLaunchUnknownFailure) +
		b.failStuckAssignmentsIn(ctx, AssignmentTerminalOpened, terminalOpenTimeoutFailure)
}

func (b *Broker) failStuckAssignmentsIn(ctx context.Context, state, reason string) int {
	rows, err := b.Store.ListOpenedIn(ctx, ledger.TableRootAssignments, state, assignmentListLimit)
	if err != nil {
		return 0
	}
	failed := 0
	for _, o := range rows {
		if !b.stuckOpening(o.UpdatedAt) {
			continue
		}
		var out RootAssignment
		changed := false
		_, err := b.Store.UpdateOpened(ctx, ledger.TableRootAssignments, o.ID, func(cur ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
			var a RootAssignment
			if cur.State != state || !b.stuckOpening(cur.UpdatedAt) ||
				json.Unmarshal(cur.Record, &a) != nil || a.State != state {
				return nil, nil, nil
			}
			a.State, a.Failure = AssignmentFailed, reason
			out, changed = a, true
			body, _ := json.Marshal(a)
			payload, _ := json.Marshal(map[string]any{"root_assignment": a.ID, "state": a.State,
				"reason": ReasonTerminalOpenTimeout})
			return &ledger.Opened{ID: cur.ID, State: a.State, Record: body, CreatedAt: cur.CreatedAt, UpdatedAt: b.now()},
				[]ledger.Event{{Kind: "root_assignment." + ReasonTerminalOpenTimeout, Subject: a.ID, Payload: payload}}, nil
		})
		if err != nil || !changed {
			continue
		}
		failed++
		if out.BotOwner != nil {
			if rootChanged := b.rootChangedSink(); rootChanged != nil {
				_ = rootChanged(ctx, out.ID)
			}
		}
		if b.Outbox.RootAssignmentSettled != nil {
			b.Outbox.RootAssignmentSettled(ctx, out)
		}
	}
	return failed
}

func (b *Broker) failStuckHandoffs(ctx context.Context) int {
	rows, err := b.Store.ListOpenedIn(ctx, ledger.TableHandoffs, HandoffOpening, handoffListLimit)
	if err != nil {
		return 0
	}
	failed := 0
	for _, o := range rows {
		if !b.stuckOpening(o.UpdatedAt) {
			continue
		}
		var out Handoff
		changed := false
		_, err := b.Store.UpdateOpened(ctx, ledger.TableHandoffs, o.ID, func(cur ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
			h, derr := decodeHandoff(cur)
			if cur.State != HandoffOpening || !b.stuckOpening(cur.UpdatedAt) || derr != nil || h.State != HandoffOpening {
				return nil, nil, nil
			}
			// spawn_failed is the handoff's one failed state on the wire: the
			// receiver was not given the line.
			h.State, h.Failure = HandoffSpawnFailed, handoffOpenTimeoutFailure
			out, changed = h, true
			body, _ := json.Marshal(h)
			payload, _ := json.Marshal(map[string]any{"handoff": h.ID, "state": h.State,
				"reason": ReasonHandoffOpenTimeout})
			return &ledger.Opened{ID: cur.ID, State: h.State, Record: body, CreatedAt: cur.CreatedAt, UpdatedAt: b.now()},
				[]ledger.Event{{Kind: "handoff." + ReasonHandoffOpenTimeout, Subject: h.ID, Payload: payload}}, nil
		})
		if err != nil || !changed {
			continue
		}
		failed++
		// The sender was never told how its handoff went; it is now.
		if out.Receipt == "" {
			b.handoffReceipt(ctx, out)
		}
	}
	return failed
}
