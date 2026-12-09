package orchestrator

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// stuckClock is a clock a test moves by hand.
type stuckClock struct{ at time.Time }

func (c *stuckClock) now() time.Time { return c.at }

func stuckBroker(t *testing.T) (*Broker, context.Context, *stuckClock, *[]model.RootAssignment) {
	t.Helper()
	b, ctx := newTestBroker(t)
	clock := &stuckClock{at: time.Unix(1_790_000_000, 0)}
	b.Ledger.Clock = clock.now
	settled := &[]model.RootAssignment{}
	b.Ledger.Outbox.RootAssignmentSettled = func(_ context.Context, a model.RootAssignment) { *settled = append(*settled, a) }
	return b, ctx, clock, settled
}

func seedAssignment(t *testing.T, b *Broker, ctx context.Context, id, state string) {
	t.Helper()
	a := model.RootAssignment{ID: id, State: state, Assistant: "claude", Label: "Board item",
		CreatedAt: b.Ledger.Now().Unix(), Executor: &openedSession{TerminalID: "%90"}}
	if err := b.Coordination.CreateOpened(ctx, ledger.TableRootAssignments, id, state, a, "root_assignment.accepted", b.Ledger.Now()); err != nil {
		t.Fatal(err)
	}
}

func seedHandoff(t *testing.T, b *Broker, ctx context.Context, id, state string) {
	t.Helper()
	h := brokerstate.Handoff{ID: id, State: state, Assistant: "claude", CreatedAt: b.Ledger.Now().Unix()}
	if err := b.Coordination.CreateOpened(ctx, ledger.TableHandoffs, id, state, h, "handoff.opening", b.Ledger.Now()); err != nil {
		t.Fatal(err)
	}
}

func assignmentState(t *testing.T, b *Broker, ctx context.Context, id string) model.RootAssignment {
	t.Helper()
	a, err := b.Coordination.RootAssignmentByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func handoffState(t *testing.T, b *Broker, ctx context.Context, id string) brokerstate.Handoff {
	t.Helper()
	o, err := proposalstore.NewHandover(testSQLite(b.Ledger.Store).DB()).ReadOpened(ctx, ledger.TableHandoffs, id)
	if err != nil {
		t.Fatal(err)
	}
	h, err := decodeHandoff(o)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func events(t *testing.T, b *Broker, ctx context.Context, kind string) int {
	t.Helper()
	n, err := testSQLite(b.Ledger.Store).EventCount(ctx, kind)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// The row G6 found: a Root Assignment at terminal_opened since a daemon
// stopped mid-opening, and a handoff at opening for the same reason.
func TestAnOpeningLeftForMoreThanThirtyMinutesIsFailed(t *testing.T) {
	b, ctx, clock, settled := stuckBroker(t)
	seedAssignment(t, b, ctx, "a-stuck", model.AssignmentTerminalOpened)
	seedHandoff(t, b, ctx, "h-stuck", brokerstate.HandoffOpening)

	clock.at = clock.at.Add(30*time.Minute + time.Second)
	if p := b.Beat.Pass(ctx); p.StuckOpenings != 2 {
		t.Fatalf("the pass failed %d stuck openings, want 2", p.StuckOpenings)
	}

	a := assignmentState(t, b, ctx, "a-stuck")
	if a.State != model.AssignmentFailed || !strings.HasPrefix(a.Failure, beatsvc.ReasonTerminalOpenTimeout+": ") {
		t.Fatalf("the stuck assignment is %q (failure %q), want failed with %s", a.State, a.Failure, beatsvc.ReasonTerminalOpenTimeout)
	}
	if len(*settled) != 1 || (*settled)[0].ID != "a-stuck" || (*settled)[0].State != model.AssignmentFailed {
		t.Fatalf("the Board was told %+v, want the failed assignment once", *settled)
	}
	h := handoffState(t, b, ctx, "h-stuck")
	if h.State != brokerstate.HandoffSpawnFailed || !strings.HasPrefix(h.Failure, beatsvc.ReasonHandoffOpenTimeout+": ") {
		t.Fatalf("the stuck handoff is %q (failure %q), want spawn_failed with %s", h.State, h.Failure, beatsvc.ReasonHandoffOpenTimeout)
	}
	if n := events(t, b, ctx, "root_assignment."+beatsvc.ReasonTerminalOpenTimeout); n != 1 {
		t.Fatalf("%d terminal_open_timeout events, want 1", n)
	}
	if n := events(t, b, ctx, "handoff."+beatsvc.ReasonHandoffOpenTimeout); n != 1 {
		t.Fatalf("%d handoff_open_timeout events, want 1", n)
	}

	// A second sweep over rows already failed does nothing.
	clock.at = clock.at.Add(time.Hour)
	if p := b.Beat.Pass(ctx); p.StuckOpenings != 0 {
		t.Fatalf("a second pass failed %d openings again", p.StuckOpenings)
	}
	if n := events(t, b, ctx, "root_assignment."+beatsvc.ReasonTerminalOpenTimeout); n != 1 {
		t.Fatalf("a second pass recorded the timeout again: %d events", n)
	}
	if n := events(t, b, ctx, "handoff."+beatsvc.ReasonHandoffOpenTimeout); n != 1 {
		t.Fatalf("a second pass recorded the handoff timeout again: %d events", n)
	}
	if len(*settled) != 1 {
		t.Fatalf("a second pass told the Board again: %+v", *settled)
	}
}

func TestAnOpeningTwentyNineMinutesOldIsLeftAlone(t *testing.T) {
	b, ctx, clock, settled := stuckBroker(t)
	seedAssignment(t, b, ctx, "a-young", model.AssignmentTerminalOpened)
	seedHandoff(t, b, ctx, "h-young", brokerstate.HandoffOpening)

	clock.at = clock.at.Add(29 * time.Minute)
	if n := b.Beat.FailStuckOpenings(ctx); n != 0 {
		t.Fatalf("%d openings failed at 29 minutes", n)
	}
	if a := assignmentState(t, b, ctx, "a-young"); a.State != model.AssignmentTerminalOpened || a.Failure != "" {
		t.Fatalf("a 29-minute assignment became %q (%q)", a.State, a.Failure)
	}
	if h := handoffState(t, b, ctx, "h-young"); h.State != brokerstate.HandoffOpening || h.Failure != "" {
		t.Fatalf("a 29-minute handoff became %q (%q)", h.State, h.Failure)
	}
	if len(*settled) != 0 {
		t.Fatalf("the Board was told about a row that is still opening: %+v", *settled)
	}
}

// A row that moved on, or that its opening request touched, is not
// overwritten: the age that counts is the row's last change, read inside the
// write.
func TestAnOpeningThatMovedOnIsNotOverwritten(t *testing.T) {
	b, ctx, clock, settled := stuckBroker(t)
	seedAssignment(t, b, ctx, "a-briefed", model.AssignmentTerminalOpened)
	seedAssignment(t, b, ctx, "a-touched", model.AssignmentTerminalOpened)
	seedHandoff(t, b, ctx, "h-delivered", brokerstate.HandoffOpening)

	clock.at = clock.at.Add(20 * time.Minute)
	if _, err := b.Coordination.UpdateAssignment(ctx, "a-briefed", "root_assignment.briefed", func(x *model.RootAssignment) {
		x.State, x.BriefedAt = model.AssignmentBriefed, b.Ledger.Now().Unix()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Coordination.UpdateAssignment(ctx, "a-touched", "root_assignment.briefing", func(x *model.RootAssignment) {
		x.BriefAttemptedAt = b.Ledger.Now().Unix()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Coordination.UpdateHandoff(ctx, "h-delivered", "handoff.delivered", func(x *brokerstate.Handoff) {
		x.State, x.DeliveredAt = brokerstate.HandoffDelivered, b.Ledger.Now().Unix()
	}); err != nil {
		t.Fatal(err)
	}

	// 40 minutes after they were opened, 20 after they last changed.
	clock.at = clock.at.Add(20 * time.Minute)
	if n := b.Beat.FailStuckOpenings(ctx); n != 0 {
		t.Fatalf("%d rows that moved on were failed", n)
	}
	if a := assignmentState(t, b, ctx, "a-briefed"); a.State != model.AssignmentBriefed || a.Failure != "" {
		t.Fatalf("a briefed assignment became %q (%q)", a.State, a.Failure)
	}
	if a := assignmentState(t, b, ctx, "a-touched"); a.State != model.AssignmentTerminalOpened || a.Failure != "" {
		t.Fatalf("an assignment touched 20 minutes ago became %q (%q)", a.State, a.Failure)
	}
	if h := handoffState(t, b, ctx, "h-delivered"); h.State != brokerstate.HandoffDelivered || h.Failure != "" {
		t.Fatalf("a delivered handoff became %q (%q)", h.State, h.Failure)
	}

	// Long after: the briefed and delivered rows still stand; the touched
	// one that never moved on is failed.
	clock.at = clock.at.Add(24 * time.Hour)
	if n := b.Beat.FailStuckOpenings(ctx); n != 1 {
		t.Fatalf("%d rows failed a day later, want only the one still opening", n)
	}
	if a := assignmentState(t, b, ctx, "a-briefed"); a.State != model.AssignmentBriefed {
		t.Fatalf("a briefed assignment became %q a day later", a.State)
	}
	if h := handoffState(t, b, ctx, "h-delivered"); h.State != brokerstate.HandoffDelivered {
		t.Fatalf("a delivered handoff became %q a day later", h.State)
	}
	if len(*settled) != 1 || (*settled)[0].ID != "a-touched" {
		t.Fatalf("the Board was told %+v, want only a-touched", *settled)
	}
}
