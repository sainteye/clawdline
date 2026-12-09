package orchestrator

import (
	"context"
	"errors"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/squadfiles"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestGrokDispatchOwnsTheWorkspaceAndBriefsOnlyOnce(t *testing.T) {
	b, ctx := newTestBroker(t)
	repo := gitRepo(t)
	const id = "d8400001-0000-4000-8000-000000000001"
	ownedIO(b).OnProviderAvailable = func(_ context.Context, assistant string) bool { return assistant == "grok" }
	opens, sends := 0, 0
	var row session.Session
	ownedIO(b).OnOpenChild = func(_ context.Context, r brokerstate.Record, cwd, _ string, _ squadfiles.Files, _ workflowlaunch.Prepared) (brokerstate.OwnedChild, error) {
		opens++
		if r.Assistant != "grok" || r.PermissionMode != "full" || r.Worktree == nil || cwd != r.Worktree.Path {
			t.Fatalf("worker launch: assistant=%q permission=%q worktree=%v", r.Assistant, r.PermissionMode, r.Worktree)
		}
		out := ownedFixture(cwd)
		out.Row.Assistant = session.AssistantGrok
		out.ReasoningEffort = ""
		row = out.Row
		return out, nil
	}
	b.Beat.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Sources: map[string]bool{"owned": true}, Sessions: []session.Session{row}}
	}
	termIO(b).OnType = func(ctx context.Context, pane, line string) error {
		sends++
		r, _, err := b.Ledger.Record(ctx, id)
		if err != nil || r.PermissionMode != "full" || r.ChildConversationID != row.ConversationID || pane != row.ID {
			t.Fatal("first input preceded durable ownership")
		}
		_, err = b.Ledger.Accept(ctx, id, w1Secret)
		return err
	}
	writeBrief(t, b, id, repo, map[string]any{"assistant": "grok", "permission_mode": "ask", "isolation": "worktree", "claims": []string{"program.go"}})
	inv, err := b.Maintenance.ReadInventory(ctx, repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true, Generation: inv.Generation}
	out, err := b.Dispatch.Dispatch(ctx, req)
	if err != nil || out.Record.State != model.StateBriefed {
		t.Fatalf("dispatch=%+v %v", out.Record, err)
	}
	if _, err := b.Dispatch.Dispatch(ctx, req); err != nil {
		t.Fatal(err)
	}
	if opens != 1 || sends != 1 {
		t.Fatalf("opens=%d sends=%d", opens, sends)
	}
}

func TestGrokDispatchUsesFullForEveryValidTaskPermission(t *testing.T) {
	b, _ := newTestBroker(t)
	if _, err := nextconfig.Open(b.Ledger.Dir).Set(map[string]any{"orchestrator_permission": "ask"}); err != nil {
		t.Fatal(err)
	}
	ownedIO(b).OnProviderAvailable = func(context.Context, string) bool { return true }
	ownedIO(b).OnOpenChild = func(context.Context, brokerstate.Record, string, string, squadfiles.Files, workflowlaunch.Prepared) (brokerstate.OwnedChild, error) {
		t.Fatal("reading a draft opened a worker")
		return brokerstate.OwnedChild{}, nil
	}
	const id = "d8400002-0000-4000-8000-000000000002"
	for _, mode := range []string{"", "ask", "edits", "full"} {
		writeBrief(t, b, id, b.Ledger.Dir, map[string]any{"assistant": "grok", "permission_mode": mode})
		r, err := b.Dispatch.ReadDraft(id)
		if err != nil || r.PermissionMode != "full" {
			t.Errorf("permission %q: admitted %q, err=%v", mode, r.PermissionMode, err)
		}
	}
	writeBrief(t, b, id, b.Ledger.Dir, map[string]any{"assistant": "grok", "permission_mode": "invalid"})
	_, err := b.Dispatch.ReadDraft(id)
	var refusal model.Refusal
	if !errors.As(err, &refusal) || refusal.Code != "bad_task" {
		t.Fatalf("invalid permission refusal=%v", err)
	}
}

func TestGrokCompletionNoticesUseTheNativeReceiptPath(t *testing.T) {
	row := session.Session{Assistant: session.AssistantGrok, Backend: session.BackendOwned, Binding: session.BindingProtocol}
	if !nativeNoticeTarget(row) {
		t.Fatal("Grok notice fell back to terminal typing")
	}
	row.Backend = session.BackendTmux
	if nativeNoticeTarget(row) {
		t.Fatal("unverified Grok TUI admitted as protocol")
	}
	if dispatchsvc.ComposerReady("fake prompt", session.AssistantGrok) || brokerstate.ReadComposer("fake prompt", session.AssistantGrok) != outboxsvc.ComposerNone {
		t.Fatal("unverified terminal composer admitted")
	}
}
