package orchestrator

import (
	"context"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// A Bot closes a Root it opened through message_work close, naming the
// Root Assignment id its work link carries. The close goes through the
// audited closer once; a repeat reads the closure receipt.
func TestBotClosesARootItOpened(t *testing.T) {
	b, ctx, q, _ := assistantRootFixture(t)
	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || a.Executor == nil {
		t.Fatalf("open = %+v %v", a, err)
	}
	calls := 0
	b.CloseBotRoot = func(ctx context.Context, got RootAssignment) error {
		calls++
		if got.ID != a.ID {
			t.Errorf("closer got %s, want %s", got.ID, a.ID)
		}
		sess := session.Session{ID: got.Executor.TerminalID, Backend: session.Backend(got.Executor.Backend),
			Assistant: session.Assistant(got.Assistant), ConversationID: rootConversation}
		return b.RecordRootClosure(ctx, got.ID, sess, "close", false)
	}
	for _, round := range []int{0, 1} {
		link, err := b.AssistantCloseWork(ctx, q.Actor, a.ID, round)
		if err != nil {
			t.Fatalf("close = %v", err)
		}
		if link.TaskID != a.ID || link.State != pa.WorkUnknown || link.FinishedAt.IsZero() {
			t.Fatalf("closed Root link = %+v", link)
		}
	}
	if calls != 1 {
		t.Fatalf("closer ran %d times, want once", calls)
	}
}

// Another Bot conversation's Root is not this Bot's to close, and an audit
// that finds unfinished work keeps the Root open with a typed refusal.
func TestBotRootCloseIsOwnedAndNeverForced(t *testing.T) {
	b, ctx, q, _ := assistantRootFixture(t)
	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || a.Executor == nil {
		t.Fatalf("open = %+v %v", a, err)
	}
	calls := 0
	b.CloseBotRoot = func(context.Context, RootAssignment) error {
		calls++
		return &BotRootCloseRefusal{Code: "close_blocked"}
	}
	if _, err := b.AssistantCloseWork(ctx, q.Actor, a.ID, 1); pa.Code(err) != pa.ReadOnly {
		t.Fatalf("blocked close = %v, want read only", err)
	}
	stored, err := b.RootAssignmentByID(ctx, a.ID)
	if err != nil || stored.Closure != nil {
		t.Fatalf("a blocked close recorded a closure: %+v %v", stored.Closure, err)
	}
	if _, err := b.updateAssignment(ctx, a.ID, "test.other_owner", func(x *RootAssignment) {
		x.BotOwner.Fence.Project.ProjectID = "another-project"
	}); err != nil {
		t.Fatal(err)
	}
	calls = 0
	if _, err := b.AssistantCloseWork(ctx, q.Actor, a.ID, 1); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("another Project's Root = %v, want scope denied", err)
	}
	if calls != 0 {
		t.Fatalf("closer ran for a Root this Bot does not own")
	}
}
