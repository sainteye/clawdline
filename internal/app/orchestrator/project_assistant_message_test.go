package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type typedLine struct{ terminal, text string }

// dispatchedWork dispatches one Bot task through the real door and returns it
// briefed and running in %80, with every later typed line recorded.
func dispatchedWork(t *testing.T) (*Broker, context.Context, pa.WorkRequest, brokerstate.Record, *[]typedLine) {
	t.Helper()
	b, ctx, current, q, _ := assistantBrokerFixture(t)
	current.BotAgent = "claude"
	testBridge(b).OnWorkCompleted = func(context.Context, botsvc.AssistantWorkSnapshot) error { return nil }
	b.Host.Live = func(context.Context) []session.Session {
		return []session.Session{{ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantCodex, ConversationID: "worker-conversation"}}
	}
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	r, err := b.Ledger.Mutate(ctx, out.Record.ID, "task.accepted", func(r *brokerstate.Record) error {
		r.State = model.StateBriefed
		r.AssistantOwner.BotName = "Atlas"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.ChildTerminalID != "%80" {
		t.Fatalf("worker terminal %q", r.ChildTerminalID)
	}
	var typed []typedLine
	termIO(b).OnType = func(_ context.Context, terminal, text string) error {
		typed = append(typed, typedLine{terminal, text})
		return nil
	}
	return b, ctx, q, r, &typed
}

func TestABotMessageReachesTheWorkSessionItDispatched(t *testing.T) {
	b, ctx, q, r, typed := dispatchedWork(t)
	got, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "Look at the backend first.", "k1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Stage != outboxsvc.StageDelivered || got.AcceptedAt.IsZero() || got.At.IsZero() || got.Replayed {
		t.Fatalf("answer %+v; want delivered with both moments", got)
	}
	bound, _, err := b.Ledger.Record(ctx, r.ID)
	if err != nil || bound.ChildConversationID != "worker-conversation" {
		t.Fatalf("worker conversation was not bound before delivery: %q, %v", bound.ChildConversationID, err)
	}
	if len(*typed) != 1 || (*typed)[0].terminal != "%80" {
		t.Fatalf("typed %+v; want one line in the worker's terminal", *typed)
	}
	m, ok := transcript.SessionMessage((*typed)[0].text, 1)
	if !ok {
		t.Fatalf("not a session message envelope: %q", (*typed)[0].text)
	}
	if m.Source != "Atlas (dispatcher)" || m.SourceAssistant != "claude" || !strings.Contains(m.Text, "來自 Atlas（派工者）") ||
		!strings.Contains(m.Text, "not the person's authorization") || !strings.HasSuffix(m.Text, "Look at the backend first.") {
		t.Fatalf("the worker cannot tell who sent it or that it grants nothing: %+v", m)
	}

	// The same key is the first answer again and types nothing more.
	again, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "Look at the backend first.", "k1")
	if err != nil || !again.Replayed || again.Stage != outboxsvc.StageDelivered {
		t.Fatalf("resend %+v %v", again, err)
	}
	if _, err = b.AssistantMessageWork(ctx, q.Actor, r.ID, "Something else.", "k1"); refusalCode(err) != "idempotency_key_reused" {
		t.Fatalf("the key with another text answered %v", err)
	}
	if len(*typed) != 1 {
		t.Fatalf("typed %d times for one key", len(*typed))
	}
}

func TestABotCannotMessageWorkItDoesNotOwnOrThatIsNotRunning(t *testing.T) {
	b, ctx, q, r, typed := dispatchedWork(t)

	if _, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, strings.Repeat("x", pa.MaxWorkMessageBytes+1), "big"); pa.Code(err) != pa.CapacityFull {
		t.Fatalf("oversize answered %v", err)
	}

	if _, err := b.Ledger.Mutate(ctx, r.ID, "test.owner", func(r *brokerstate.Record) error {
		r.AssistantOwner.Fence.Key.MachineID = "another-machine"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "hi", "foreign"); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("another machine's task answered %v", err)
	}
	if _, err := b.Ledger.Mutate(ctx, r.ID, "test.owner", func(r *brokerstate.Record) error {
		r.AssistantOwner.Fence.Key.MachineID = q.Actor.Fence.Key.MachineID
		r.AssistantOwner.Fence.Project = q.Actor.Fence.Project
		r.State = model.StateQueued
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "hi", "early"); pa.Code(err) != pa.Offline {
		t.Fatalf("an unbriefed task answered %v", err)
	}
	if _, err := b.Ledger.Mutate(ctx, r.ID, "task.accepted", func(r *brokerstate.Record) error { r.State = model.StateBriefed; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Dispatch.Settle(ctx, r.ID, model.StateCancelled, "cancelled", (*taskdir.Result)(nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "hi", "late"); pa.Code(err) != pa.Expired {
		t.Fatalf("a finished task answered %v", err)
	}
	if len(*typed) != 0 {
		t.Fatalf("a refused message was typed: %+v", *typed)
	}
	// A refusal gives the key back: it was never used for anything.
	if _, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "hi", "early"); pa.Code(err) != pa.Expired {
		t.Fatalf("a released key answered %v", err)
	}
}

// Another conversation of the dispatching Bot, and any other Bot of its
// Project on this machine, message the work as its dispatcher would.
func TestEveryBotOfTheProjectMessagesItsDispatchedWork(t *testing.T) {
	b, ctx, q, r, typed := dispatchedWork(t)
	for i, alter := range []func(*brokerstate.Record){
		func(r *brokerstate.Record) { r.AssistantOwner.Fence.ConversationID = "another-chat" },
		func(r *brokerstate.Record) { r.AssistantOwner.Fence.Key.BotID = "atlas" },
	} {
		if _, err := b.Ledger.Mutate(ctx, r.ID, "test.owner", func(r *brokerstate.Record) error { alter(r); return nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "hi", fmt.Sprintf("peer-%d", i)); err != nil {
			t.Fatalf("a Bot of the same Project could not message the work: %v", err)
		}
	}
	if len(*typed) != 2 {
		t.Fatalf("typed %d messages, want 2", len(*typed))
	}
}

// A finished task whose own work Session is still open is resumed by the
// message. Once that Session is gone, or the broker is closing it, the
// refusal stays: that is the worker's state, not a permission rule.
func TestABotMessageResumesAFinishedTaskWhoseSessionIsStillOpen(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	worker := session.Session{ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantCodex, ConversationID: "worker-conversation"}
	live := []session.Session{worker}
	b.Host.Live = func(context.Context) []session.Session { return live }
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	_, secret, err := taskdir.LoadCredential(b.Ledger.Resources.Tasks.Path(out.Record.ID))
	if err != nil {
		t.Fatal(err)
	}
	r, err := b.Ledger.Accept(ctx, out.Record.ID, secret)
	if err != nil {
		t.Fatal(err)
	}
	if r = b.Dispatch.NoteChildConversation(ctx, b.Beat.Read(ctx), r); r.ChildConversationID != worker.ConversationID {
		t.Fatalf("worker was not bound to its conversation: %+v", r)
	}
	typed := 0
	termIO(b).OnType = func(context.Context, string, string) error { typed++; return nil }
	if _, err = b.Ledger.Mutate(ctx, r.ID, "test.finished", func(r *brokerstate.Record) error { r.State = model.StateSuccess; return nil }); err != nil {
		t.Fatal(err)
	}
	got, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "One more thing.", "resume")
	if err != nil || got.Stage != outboxsvc.StageDelivered || typed != 1 {
		t.Fatalf("finished task with an open Session: %+v %v, typed %d", got, err, typed)
	}
	live = []session.Session{{ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantCodex, ConversationID: "someone-else"}}
	if _, err = b.AssistantMessageWork(ctx, q.Actor, r.ID, "Still there?", "replaced"); pa.Code(err) != pa.Expired {
		t.Fatalf("a replaced work Session answered %v", err)
	}
	live = nil
	if _, err = b.AssistantMessageWork(ctx, q.Actor, r.ID, "Still there?", "gone"); pa.Code(err) != pa.Expired {
		t.Fatalf("a gone work Session answered %v", err)
	}
	if typed != 1 {
		t.Fatalf("a refused message was typed: %d", typed)
	}
}

// A Bot's thread worker dispatches for the owner the host resolved for it.
// Reaching work never depends on that owner: it depends on the task's
// Project and machine only.
func TestAResolvedWorkOwnerReachesOnlyThatOwnersWork(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	typed := 0
	termIO(b).OnType = func(context.Context, string, string) error { typed++; return nil }
	for _, c := range []struct {
		name  string
		alter func(*pa.Fence)
		ok    bool
	}{
		{"another machine", func(f *pa.Fence) { f.Key.MachineID = "elsewhere" }, false},
		{"another Project", func(f *pa.Fence) { f.Project.ProjectID = "elsewhere" }, true},
		{"another Bot of the Project", func(f *pa.Fence) { f.Key.BotID, f.ConversationID = "atlas", "atlas-chat" }, true},
	} {
		owner := q.Actor.Fence
		c.alter(&owner)
		r, err := b.Ledger.Mutate(ctx, out.Record.ID, "task.accepted", func(r *brokerstate.Record) error {
			r.State = model.StateBriefed
			r.AssistantOwner.Fence = owner
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		_, statusErr := b.AssistantStatus(ctx, q.Actor, r.ID)
		_, messageErr := b.AssistantMessageWork(ctx, q.Actor, r.ID, "Add the new spec.", "k-"+c.name)
		if c.ok && (statusErr != nil || messageErr != nil) {
			t.Fatalf("%s: refused %v / %v", c.name, statusErr, messageErr)
		}
		if !c.ok && (pa.Code(statusErr) != pa.ScopeDenied || pa.Code(messageErr) != pa.ScopeDenied) {
			t.Fatalf("%s: reached the work: %v / %v", c.name, statusErr, messageErr)
		}
	}
	if typed != 2 {
		t.Fatalf("typed %d messages, want 2 same-machine messages", typed)
	}
}

// Reading and messaging work need no worktree ability: a Bot in a personal
// workspace, or one whose policy no longer dispatches, still reaches the work
// it dispatched. Starting new work is still refused.
func TestWorkReadsAndMessagesDoNotNeedDispatchAbility(t *testing.T) {
	b, ctx, current, q, _ := assistantBrokerFixture(t)
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.Ledger.Mutate(ctx, out.Record.ID, "task.accepted", func(r *brokerstate.Record) error { r.State = model.StateBriefed; return nil }); err != nil {
		t.Fatal(err)
	}
	termIO(b).OnType = func(context.Context, string, string) error { return nil }
	current.DispatchAllowed = false
	if _, err = b.AssistantStatus(ctx, q.Actor, out.Record.ID); err != nil {
		t.Fatalf("status without dispatch ability: %v", err)
	}
	if _, err = b.AssistantMessageWork(ctx, q.Actor, out.Record.ID, "Carry on.", "no-dispatch"); err != nil {
		t.Fatalf("message without dispatch ability: %v", err)
	}
	if err = b.ValidateAssistantWork(ctx, q); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("new work without dispatch ability: %v", err)
	}
}
