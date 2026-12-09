package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/squadfiles"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/skills"
)

func ownedFixture(cwd string) brokerstate.OwnedChild {
	return brokerstate.OwnedChild{Row: session.Session{ID: "owned:acp:synthetic", Backend: session.BackendOwned,
		Assistant: session.AssistantAntigravity, Binding: session.BindingProtocol,
		ConversationID: "synthetic-native", CWD: cwd, State: session.StateIdle},
		Model: "synthetic-model", ReasoningEffort: "high"}
}

func TestOwnedChildDispatchBindingAndExistingReceipts(t *testing.T) {
	b, ctx := newTestBroker(t)
	repo := gitRepo(t)
	const id = "d8300001-0000-4000-8000-000000000001"
	snapshot, err := skills.ResolveWorkflow("poteto", true)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := testSQLite(b.Ledger.Store).Work.Workflow.PrepareWorkflowLaunch(ctx, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := testSQLite(b.Ledger.Store).Work.Workflow.RecordWorkflowTerminal(ctx, parent.ID, "%parent"); err != nil {
		t.Fatal(err)
	}
	if err := testSQLite(b.Ledger.Store).Work.Workflow.BindWorkflowConversation(ctx, parent.ID, "%parent", rootConversation); err != nil {
		t.Fatal(err)
	}
	configDir := t.TempDir()
	nextconfig.Open(configDir).Set(map[string]any{"codegraph_enabled": false, "workflow_profile": "off"})
	launchIO(b).OnPrepareWorkflow = (workflowlaunch.Service{Store: testSQLite(b.Ledger.Store), Dir: configDir, Resolve: skills.ResolveWorkflow}).Prepare
	ownedIO(b).OnAvailable = func(context.Context) bool { return true }
	b.Dispatch.TerminalCapabilities = fakeTerminals(lacks(ports.CapReadScreen, "no terminal"), lacks(ports.CapSendKeys, "no terminal"))
	termIO(b).OnScreen = func(context.Context, string) (string, bool) { t.Fatal("owned screen read"); return "", false }
	resolved, opens, sends := 0, 0, 0
	b.testSquad().OnResolveSnapshot = func(_ context.Context, role, cwd string) (json.RawMessage, error) {
		resolved++
		return json.RawMessage(`{"definition_id":"clawdline.persona.backend","scope_id":"global","definition":{"version":"1","body":"Synthetic role"}}`), nil
	}
	var row session.Session
	ownedIO(b).OnOpenChild = func(_ context.Context, r brokerstate.Record, cwd, launch string, files squadfiles.Files, workflow workflowlaunch.Prepared) (brokerstate.OwnedChild, error) {
		opens++
		if workflow.ID == "" || !strings.Contains(workflow.Text, "clawdline codegraph query") {
			t.Fatal("Gemini child lost parent consent")
		}
		if r.Worktree == nil || cwd != r.Worktree.Path || strings.Join(r.Claims, ",") != "worker.go" {
			t.Fatal("original worktree/claims lost")
		}
		if launch == "" || files.PromptPath == "" {
			t.Fatal("missing original squad")
		}
		if body, err := os.ReadFile(files.PromptPath); err != nil || !strings.Contains(string(body), "Synthetic role") {
			t.Fatal("missing role prompt")
		}
		out := ownedFixture(cwd)
		row = out.Row
		return out, nil
	}
	b.Beat.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Sources: map[string]bool{"owned": true}, Sessions: []session.Session{row}}
	}
	termIO(b).OnType = func(ctx context.Context, terminal, line string) error {
		sends++
		r, _, err := b.Ledger.Record(ctx, id)
		if err != nil || r.State != model.StateSpawning || r.ChildConversationID != row.ConversationID || r.ChildTerminalID != terminal || r.SpawnedAt.IsZero() || r.Model != "synthetic-model" || r.ReasoningEffort != "high" {
			t.Fatal("binding/facts not durable before send")
		}
		_, _, ok, err := squadstore.NewLaunch(testSQLite(b.Ledger.Store).DB()).SquadSnapshotForConversation(ctx, row.ConversationID)
		if err != nil || !ok {
			t.Fatal("squad not bound before send")
		}
		workflow, found, err := testSQLite(b.Ledger.Store).Work.Workflow.WorkflowSnapshotForConversation(ctx, row.ConversationID)
		if err != nil || !found || !workflow.CodeGraphEnabled {
			t.Fatal("workflow not bound before first Gemini input", err)
		}
		if !strings.Contains(line, dispatchsvc.FirstLine(r, b.Host.Language)) {
			t.Fatal("wrong first input")
		}
		if strings.Contains(line, w1Secret) {
			t.Fatal("synthetic credential reached the owned Gemini first input")
		}
		_, secret, err := taskdir.LoadCredential(b.Ledger.Resources.Tasks.Path(id))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.Ledger.Accept(ctx, id, secret); err != nil {
			t.Fatal(err)
		}
		return nil
	}
	writeBrief(t, b, id, repo, map[string]any{"assistant": "antigravity", "persona": "backend", "claims": []string{"worker.go"}, "isolation": "worktree"})
	inv, err := b.Maintenance.ReadInventory(ctx, repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true, Generation: inv.Generation})
	if err != nil {
		t.Fatal(err)
	}
	if out.Record.State != model.StateBriefed || out.Record.ChildConversationID != row.ConversationID || opens != 1 || sends != 1 || resolved != 1 {
		t.Fatal("dispatch lost concurrent accept or duplicated launch")
	}
	result := taskdir.Result{Protocol: brokerstate.Protocol, TaskID: id, Secret: w1Secret, Status: "success", Summary: "Synthetic completion"}
	body, _ := json.Marshal(result)
	if err := os.WriteFile(filepath.Join(b.Ledger.Resources.Tasks.Path(id), "result.json"), body, 0600); err != nil {
		t.Fatal(err)
	}
	if ok, err := b.Beat.Collect(ctx, out.Record); !ok || err != nil {
		t.Fatal("existing result collector", err)
	}
	r, _, _ := b.Ledger.Record(ctx, id)
	if r.State != model.StateSuccess || r.Notice == nil {
		t.Fatal("existing settlement not used")
	}
	pushed := 0
	b.testNotifications().OnPush = func(context.Context, string, string, string, string) (int, int, error) {
		pushed++
		return 1, 0, nil
	}
	if _, err := b.AgentNotify(ctx, id, w1Secret, "Finished", "Synthetic late notification."); err != nil || pushed != 1 {
		t.Fatalf("late notification inside the grace period: %v, pushes %d", err, pushed)
	}
	if _, err := b.Land(ctx, id, brokerstate.LandingRequest{State: string(model.LandingLanded), Secret: w1Secret}); refusalCode(err) != "forbidden" {
		t.Fatalf("child credential gained formal landing authority: %v", err)
	}
	if err := os.Remove(filepath.Join(b.Ledger.Resources.Tasks.Path(id), "credential")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AgentNotify(ctx, id, w1Secret, "Finished", "Synthetic late notification."); refusalCode(err) != "task_credential_unavailable" || pushed != 1 {
		t.Fatalf("revoked credential reached the notification sender: %v, pushes %d", err, pushed)
	}
}

func TestOwnedChildFailureAndUncertainSend(t *testing.T) {
	for _, mode := range []string{"open", "config", "uncertain", "unsent"} {
		t.Run(mode, func(t *testing.T) {
			b, ctx := newTestBroker(t)
			const id = "d8300002-0000-4000-8000-000000000002"
			ownedIO(b).OnAvailable = func(context.Context) bool { return true }
			opens, sends, closes := 0, 0, 0
			owned := ownedFixture(b.Ledger.Dir)
			ownedIO(b).OnOpenChild = func(context.Context, brokerstate.Record, string, string, squadfiles.Files, workflowlaunch.Prepared) (brokerstate.OwnedChild, error) {
				opens++
				if mode == "open" {
					return brokerstate.OwnedChild{}, errors.New("open failed")
				}
				if mode == "config" {
					return owned, errors.New("config failed")
				}
				return owned, nil
			}
			b.Beat.Reading = func(context.Context) session.Inventory {
				return session.Inventory{Sources: map[string]bool{"owned": true}, Sessions: []session.Session{owned.Row}}
			}
			ownedIO(b).OnCloseChild = func(_ context.Context, id, native, cwd string) error {
				if id != owned.Row.ID || native != owned.Row.ConversationID || cwd != b.Ledger.Dir {
					t.Fatal("wrong close")
				}
				closes++
				return nil
			}
			termIO(b).OnType = func(context.Context, string, string) error {
				sends++
				if mode == "unsent" {
					return terminal.Unsent{Why: "not written"}
				}
				return errors.New("unknown send outcome")
			}
			writeBrief(t, b, id, b.Ledger.Dir, map[string]any{"assistant": "antigravity"})
			req := dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true}
			out, err := b.Dispatch.Dispatch(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "uncertain" {
				if out.Record.State != model.StateSpawning || out.Record.Unbriefed || sends != 1 {
					t.Fatal("uncertain send misclassified")
				}
				if _, err := b.Dispatch.Dispatch(ctx, req); err != nil {
					t.Fatal(err)
				}
				b.Beat.Pass(ctx)
				if opens != 1 || sends != 1 || stallCandidate(out.Record) {
					t.Fatal("uncertain send replayed or nudged")
				}
			} else {
				if out.Record.State != model.StateSpawnFailed {
					t.Fatal("failure not settled")
				}
				if (mode == "open" || mode == "config") && sends != 0 {
					t.Fatal("failed config sent prompt")
				}
				if mode != "open" && (out.Record.ChildConversationID == "" || closes == 0) {
					t.Fatal("failed launch identity/cleanup lost")
				}
			}
		})
	}
}

func TestOwnedChildCloseRequiresExactBinding(t *testing.T) {
	for _, mode := range []string{"exact", "different-native", "different-cwd", "unknown", "gone", "callback-error"} {
		t.Run(mode, func(t *testing.T) {
			b, ctx := newTestBroker(t)
			owned := ownedFixture(b.Ledger.Dir)
			r := brokerstate.Record{ID: "d8300003-0000-4000-8000-000000000003", ChildBackend: "owned", ChildTerminalID: owned.Row.ID, ChildConversationID: owned.Row.ConversationID, ProjectDir: b.Ledger.Dir}
			b.Beat.Reading = func(context.Context) session.Inventory {
				t.Fatal("owned stop must not scan terminals")
				return session.Inventory{}
			}
			closes := 0
			ownedIO(b).OnCloseChild = func(_ context.Context, id, native, cwd string) error {
				closes++
				if id != r.ChildTerminalID || native != r.ChildConversationID || cwd != r.ProjectDir {
					t.Fatal("payload lost original binding")
				}
				if mode == "callback-error" || mode == "different-native" || mode == "different-cwd" {
					return errors.New("Host refused exact binding or join failed")
				}
				return nil
			}
			effects := b.Beat.CloseChild(r, true)
			if len(effects) != 1 {
				t.Fatal("no launcher must still close owned")
			}
			got := b.runCloseChild(ctx, effects[0])
			wantDone := mode == "exact" || mode == "gone" || mode == "unknown"
			if (got.State == ledger.EffectDone) != wantDone {
				t.Fatalf("state %s", got.State)
			}
			if closes != 1 {
				t.Fatal("exact Host callback must decide the stop")
			}
		})
	}
}

func TestOwnedChildUnavailablePreservesTypedRefusal(t *testing.T) {
	b, ctx := newTestBroker(t)
	const id = "d8300004-0000-4000-8000-000000000004"
	writeBrief(t, b, id, b.Ledger.Dir, map[string]any{"assistant": "antigravity"})
	_, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true})
	if refusalCode(err) != "provider_permission_unsupported" {
		t.Fatal(err)
	}
	// Even a complete empty owned source is sufficient to conclude absence;
	// an incomplete source cannot do so, and a replacement native row is left.
	l := ledger.Linger{Pane: "owned:acp:synthetic", Backend: "owned", Session: "native", Deadline: time.Now()}
	step, _ := lingerStepFor(l, reading{Sources: map[string]bool{"owned": true}}, lingerWatch{}, "antigravity")
	if step != lingerGone {
		t.Fatal("complete empty owned source not honored")
	}
}

func TestOwnedChildLifecycleClosesWithoutLauncher(t *testing.T) {
	for _, end := range []model.State{model.StateCancelled, model.StateTimeout, model.StateSuccess} {
		t.Run(string(end), func(t *testing.T) {
			b, ctx := newTestBroker(t)
			now := time.Now()
			b.Ledger.Clock = func() time.Time { return now }
			b.testSettings().OnChildLinger = func() time.Duration { return 0 }
			b.Beat.LingerStarted = now.Add(-time.Minute)
			owned := ownedFixture(b.Ledger.Dir)
			r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: "d8300005-0000-4000-8000-000000000005", Assistant: "antigravity", State: model.StateBriefed,
				ChildBackend: "owned", ChildTerminalID: owned.Row.ID, ChildConversationID: owned.Row.ConversationID,
				ProjectDir: b.Ledger.Dir, Claims: []string{}, CreatedAt: now}
			if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("synthetic-secret"), "task.briefed"); err != nil {
				t.Fatal(err)
			}
			b.Beat.Reading = func(context.Context) session.Inventory {
				return session.Inventory{Sources: map[string]bool{"owned": true}, Sessions: []session.Session{owned.Row}}
			}
			closed := 0
			ownedIO(b).OnCloseChild = func(_ context.Context, id, native, cwd string) error {
				closed++
				if id != owned.Row.ID || native != owned.Row.ConversationID || cwd != b.Ledger.Dir {
					t.Fatal("lost close identity")
				}
				return nil
			}
			if end == model.StateCancelled {
				if _, err := b.Dispatch.CancelTask(ctx, r.ID, "Synthetic cancellation", "synthetic-key", dispatchsvc.CancelCaller{Person: true}); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := b.Dispatch.Settle(ctx, r.ID, end, "Synthetic completion", nil); err != nil {
					t.Fatal(err)
				}
				if end == model.StateSuccess {
					b.Beat.CloseLingers(ctx, b.Beat.Read(ctx))
				}
			}
			if closed != 1 {
				t.Fatalf("exact closes=%d", closed)
			}
		})
	}
}

func TestOwnedChildCancelledWhileOpeningNeverReceivesInput(t *testing.T) {
	b, ctx := newTestBroker(t)
	const id = "d8300006-0000-4000-8000-000000000006"
	ownedIO(b).OnAvailable = func(context.Context) bool { return true }
	closed := 0
	ownedIO(b).OnCloseChild = func(context.Context, string, string, string) error { closed++; return nil }
	ownedIO(b).OnOpenChild = func(ctx context.Context, _ brokerstate.Record, cwd, _ string, _ squadfiles.Files, _ workflowlaunch.Prepared) (brokerstate.OwnedChild, error) {
		if _, err := b.Dispatch.CancelTask(ctx, id, "Synthetic cancellation while opening", "synthetic-key", dispatchsvc.CancelCaller{Person: true}); err != nil {
			t.Fatal(err)
		}
		return ownedFixture(cwd), nil
	}
	termIO(b).OnType = func(context.Context, string, string) error { t.Fatal("cancelled child received input"); return nil }
	writeBrief(t, b, id, b.Ledger.Dir, map[string]any{"assistant": "antigravity"})
	out, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true})
	if err != nil || out.Record.State != model.StateCancelled || closed != 1 || out.Record.ChildConversationID == "" {
		t.Fatal("concurrent cancellation lost binding or cleanup", err)
	}
}
