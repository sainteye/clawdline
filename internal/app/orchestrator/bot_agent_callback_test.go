//go:build darwin || linux

package orchestrator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
)

func bindFixtureCallbackCaller(b *Broker, current *botsvc.AssistantCurrent) {
	testBotHost(b).OnBotCallbackAgent = func(bindingID string) (botsvc.BotCaller, bool) {
		if bindingID != current.Fence.BindingID {
			return botsvc.BotCaller{}, false
		}
		bot, ok := testBotHost(b).OnBotAgent(context.Background(), botConversation)
		if bot.Fence.BindingID == "" {
			bot.Fence = current.Fence
		}
		return bot, ok
	}
}

// `clawdline callback` from a Bot's agent answered root_unresolved: its
// notice is typed into a terminal the agent does not have. The callback now
// belongs to the Bot and its end wakes the Bot's chat.
func TestABotAgentCallbackWakesTheBot(t *testing.T) {
	b, ctx, current, _, completed := botAgentFixture(t)
	bindFixtureCallbackCaller(b, current)
	id := "c0000000-0000-4000-8000-0000000000b1"
	req := callbackRequest(t, id, "sh", "-c", "while [ ! -f release ]; do sleep 0.05; done")
	req.Dir = current.Project.Directory
	req.BotBindingID = current.Fence.BindingID
	out, err := b.Dispatch.StartCallback(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	o := out.Record.AssistantOwner
	if o == nil || o.Fence != current.Fence || o.TurnID != current.ActiveTurnID || !o.ContinueOnCompletion ||
		out.Record.Root != nil || out.Record.RootTerminalID != "" {
		t.Fatalf("not the Bot's callback: %+v owner %+v", out.Record, o)
	}
	current.ActiveTurnID = ""
	if err := os.WriteFile(filepath.Join(req.Dir, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	r := settledWithin(t, b, ctx, id, 10*time.Second)
	if r.State != model.StateSuccess || r.Notice != nil {
		t.Fatalf("settled %s with notice %+v", r.State, r.Notice)
	}
	if len(*completed) != 1 || (*completed)[0].Link.TaskID != id || (*completed)[0].Link.Title != req.Title {
		t.Fatalf("the Bot was not woken: %+v", *completed)
	}
}

func TestBotCallbackCompletionSurvivesInitialProjectionFailure(t *testing.T) {
	b, ctx, current, _, completed := botAgentFixture(t)
	bindFixtureCallbackCaller(b, current)
	projected := false
	testBridge(b).OnWorkChanged = func(context.Context, botsvc.AssistantWorkSnapshot) error {
		if !projected {
			projected = true
			return errors.New("injected callback projection failure")
		}
		return nil
	}
	req := callbackRequest(t, dispatchsvc.NewUUID(), "sh", "-c", "while [ ! -f release ]; do sleep 0.05; done")
	req.BotBindingID = current.Fence.BindingID
	if _, err := b.Dispatch.StartCallback(ctx, req); err != nil {
		t.Fatal(err)
	}
	if !projected {
		t.Fatal("the initial projection failure was not exercised")
	}
	current.ActiveTurnID = ""
	if err := os.WriteFile(filepath.Join(req.Dir, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := settledWithin(t, b, ctx, req.TaskID, 10*time.Second); r.State != model.StateSuccess {
		t.Fatalf("callback settled as %s: %s", r.State, r.Verdict)
	}
	if len(*completed) != 1 || (*completed)[0].Link.TaskID != req.TaskID || (*completed)[0].Owner.Fence.Key != current.Fence.Key {
		t.Fatalf("completion did not reach the originating Bot: %+v", *completed)
	}
}

func TestABotAgentWhoseTurnEndedOrAnUnknownConversationCannotStartACallback(t *testing.T) {
	b, ctx, current, _, _ := botAgentFixture(t)
	bindFixtureCallbackCaller(b, current)
	req := callbackRequest(t, "c0000000-0000-4000-8000-0000000000b2", "true")
	req.Dir = current.Project.Directory
	req.Root = model.RootRef{SessionID: "20000000-0000-4000-8000-000000000099", Assistant: "codex"}
	if _, err := b.Dispatch.StartCallback(ctx, req); refusalCode(err) != "root_unresolved" {
		t.Fatalf("unknown conversation answered %v", err)
	}
	req.Root.SessionID = botConversation
	if _, err := b.Dispatch.StartCallback(ctx, req); refusalCode(err) != "bot_turn_ended" {
		t.Fatalf("Bot native conversation without a binding answered %v", err)
	}
	req.BotBindingID = current.Fence.BindingID
	current.ActiveTurnID = ""

	if _, err := b.Dispatch.StartCallback(ctx, req); refusalCode(err) != "bot_turn_ended" {
		t.Fatalf("ended turn answered %v", err)
	}
	rows, _, _ := b.Ledger.Records(ctx)
	if len(rows) != 0 {
		t.Fatalf("a refusal made %d task(s)", len(rows))
	}
}

func TestCallbackDoesNotTreatAKnownBotConversationAsATerminalCaller(t *testing.T) {
	b, ctx := newTestBroker(t)
	req := callbackRequest(t, dispatchsvc.NewUUID(), "true")
	if _, err := b.Dispatch.StartCallback(ctx, req); err != nil {
		t.Fatalf("fixture terminal callback refused before the ID collision: %v", err)
	}
	settledWithin(t, b, ctx, req.TaskID, 10*time.Second)
	testBotHost(b).OnBotAgent = func(_ context.Context, sessionID string) (botsvc.BotCaller, bool) {
		return botsvc.BotCaller{Assistant: req.Root.Assistant}, sessionID == req.Root.SessionID
	}
	if _, err := b.Dispatch.StartCallback(ctx, req); refusalCode(err) != "bot_turn_ended" {
		t.Fatalf("known Bot conversation without a binding replayed a terminal callback: %v", err)
	}
	req.TaskID = dispatchsvc.NewUUID()
	if _, err := b.Dispatch.StartCallback(ctx, req); refusalCode(err) != "bot_turn_ended" {
		t.Fatalf("known Bot conversation without a binding started a terminal callback: %v", err)
	}
}

func TestBotCallbackCannotUsePreviousBindingOfResumedNativeSession(t *testing.T) {
	b, ctx, current, _, _ := botAgentFixture(t)
	bindFixtureCallbackCaller(b, current)
	oldBinding := current.Fence.BindingID
	current.ActiveTurnID = "next-turn"
	current.Fence.BindingID = "next-binding"
	current.Fence.Generation++

	req := callbackRequest(t, dispatchsvc.NewUUID(), "true")
	req.Root = model.RootRef{SessionID: botConversation, Assistant: "codex"}
	req.BotBindingID = oldBinding
	if _, err := b.Dispatch.StartCallback(ctx, req); refusalCode(err) != "bot_turn_ended" {
		t.Fatalf("old binding of the resumed session answered %v", err)
	}

	req.BotBindingID = current.Fence.BindingID
	started, err := b.Dispatch.StartCallback(ctx, req)
	if err != nil || started.Record.AssistantOwner.Fence != current.Fence {
		t.Fatalf("current binding failed: %+v, %v", started, err)
	}
	if r := settledWithin(t, b, ctx, req.TaskID, 10*time.Second); r.State != model.StateSuccess {
		t.Fatalf("callback settled as %s: %s", r.State, r.Verdict)
	}
}

func TestBotCallbackDirectoryValidationAndReplay(t *testing.T) {
	b, ctx, current, _, _ := botAgentFixture(t)
	bindFixtureCallbackCaller(b, current)
	dir := t.TempDir()
	child := filepath.Join(dir, "child")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(current.Project.Directory, "link")
	if err := os.Symlink(child, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"relative", filepath.Join(dir, "missing"), file} {
		req := callbackRequest(t, dispatchsvc.NewUUID(), "true")
		req.Dir = invalid
		req.BotBindingID = current.Fence.BindingID
		if _, err := b.Dispatch.StartCallback(ctx, req); refusalCode(err) != "bad_task" {
			t.Fatalf("dir %q: got %v, want bad_task", invalid, err)
		}
	}
	if rows, _, _ := b.Ledger.Records(ctx); len(rows) != 0 {
		t.Fatalf("refusals created %d callback task(s)", len(rows))
	}

	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{dir, link + string(filepath.Separator) + ".."} {
		id := dispatchsvc.NewUUID()
		req := callbackRequest(t, id, "true")
		req.Dir = raw
		req.BotBindingID = current.Fence.BindingID
		started, err := b.Dispatch.StartCallback(ctx, req)
		if err != nil {
			t.Fatalf("allowed dir %q refused: %v", raw, err)
		}
		if started.Record.ProjectDir != canonical || started.Record.Callback.Dir != canonical {
			t.Fatalf("callback did not record canonical dir: got project=%q callback=%q want %q",
				started.Record.ProjectDir, started.Record.Callback.Dir, canonical)
		}
		// Exact retry with the same id replays cleanly.
		replay, err := b.Dispatch.StartCallback(ctx, req)
		if err != nil || !replay.Replayed {
			t.Fatalf("same-id replay failed: %+v %v", replay, err)
		}
		// The lexical collapse of link/.. would point at the Bot's Project instead.
		conflictDir := req
		conflictDir.Dir = current.Project.Directory
		if _, err := b.Dispatch.StartCallback(ctx, conflictDir); refusalCode(err) != "callback_conflict" {
			t.Fatalf("conflicting replay directory got %v, want callback_conflict", err)
		}
		for _, change := range []func(*dispatchsvc.CallbackRequest){
			func(c *dispatchsvc.CallbackRequest) { c.Argv = []string{"false"} },
			func(c *dispatchsvc.CallbackRequest) { c.Env = map[string]string{"TERM": "dumb"} },
			func(c *dispatchsvc.CallbackRequest) { c.TimeoutMinutes++ },
		} {
			conflict := req
			change(&conflict)
			if _, err := b.Dispatch.StartCallback(ctx, conflict); refusalCode(err) != "callback_conflict" {
				t.Fatalf("conflicting replay got %v, want callback_conflict", err)
			}
		}
		if r := settledWithin(t, b, ctx, id, 10*time.Second); r.State != model.StateSuccess {
			t.Fatalf("allowed dir %q settled as %s: %s", raw, r.State, r.Verdict)
		}
	}
}

func TestBotCallbackRequiresMatchingActiveTurnFenceAndLifetime(t *testing.T) {
	b, ctx, current, _, _ := botAgentFixture(t)
	bindFixtureCallbackCaller(b, current)
	baseAgent := testBotHost(b).OnBotAgent

	for _, tc := range []struct {
		name   string
		mutate func(*botsvc.BotCaller)
	}{
		{"stale turn id after turn switch", func(c *botsvc.BotCaller) { c.TurnID = "older-turn-id" }},
		{"stale fence generation", func(c *botsvc.BotCaller) {
			c.Fence = current.Fence
			c.Fence.Generation++
		}},
		{"expired turn lifetime", func(c *botsvc.BotCaller) { c.TurnAlive = func() bool { return false } }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testBotHost(b).OnBotAgent = func(ctx context.Context, conv string) (botsvc.BotCaller, bool) {
				caller, ok := baseAgent(ctx, conv)
				if !ok {
					return botsvc.BotCaller{}, false
				}
				caller.Fence = current.Fence
				caller.TurnID = current.ActiveTurnID
				caller.TurnAlive = func() bool { return true }
				tc.mutate(&caller)
				return caller, true
			}
			req := callbackRequest(t, dispatchsvc.NewUUID(), "true")
			req.Dir = current.Project.Directory
			req.BotBindingID = current.Fence.BindingID
			if _, err := b.Dispatch.StartCallback(ctx, req); refusalCode(err) != "bot_turn_ended" {
				t.Fatalf("got %v, want bot_turn_ended", err)
			}
		})
	}
}
