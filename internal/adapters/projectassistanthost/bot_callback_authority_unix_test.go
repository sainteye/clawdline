//go:build darwin || linux

package projectassistanthost

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	hoststore "github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/config"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func bindHostBotAgent(f *hostFixture) {
	f.rawBroker.Bots.BotHost = &botsvc.BotLifecycleHostFuncs[brokerstate.Record]{
		OnBotCallbackAgent: func(bindingID string) (botsvc.BotCaller, bool) {
			bot, ok := f.h.CallbackAgent(bindingID)
			if !ok {
				return botsvc.BotCaller{}, false
			}
			return botsvc.BotCaller{Key: bot.Key, Assistant: bot.Assistant, Fence: bot.Fence,
				TurnID: bot.TurnID, TurnAlive: bot.TurnAlive}, true
		},
	}
}

func startBotCallback(ctx context.Context, f *hostFixture, sessionID, dir string, argv ...string) (dispatchsvc.Dispatched, error) {
	caller, _ := f.h.AgentCaller(sessionID)
	return f.rawBroker.Dispatch.StartCallback(ctx, dispatchsvc.CallbackRequest{
		TaskID:         dispatchsvc.NewUUID(),
		Title:          "Run Bot callback task",
		Argv:           argv,
		Dir:            dir,
		Env:            map[string]string{"PATH": os.Getenv("PATH"), "HOME": os.Getenv("HOME")},
		TimeoutMinutes: 5,
		BotBindingID:   caller.Fence.BindingID,
	})
}

func waitCallbackSettled(t *testing.T, b *orchestrator.Broker, id string) brokerstate.Record {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		r, _, err := b.Ledger.Record(context.Background(), id)
		if err == nil && r.State.Terminal() {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("callback %s did not settle (state=%s err=%v)", id, r.State, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestHostBotCallbackOutlivesTurnInUnregisteredDirectory(t *testing.T) {
	f := newHostFixture(t)
	ids := installUUIDProvider(f)
	f.start(t)
	f.enable(t)
	bindHostBotAgent(f)

	b := f.create(t, "deployer")
	if _, err := f.send(t, b, "Deploy the hosted console"); err != nil {
		t.Fatal(err)
	}
	fixtureReceive(t, f.p.sent)
	first := fixtureReceive(t, f.p.sessions)
	firstID := fixtureReceive(t, ids)

	otherDir := t.TempDir()
	release := filepath.Join(otherDir, "deploy-done")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	started, err := startBotCallback(t.Context(), f, firstID, otherDir,
		"sh", "-c", "while [ ! -f deploy-done ]; do sleep 0.05; done")
	if err != nil {
		t.Fatalf("Bot callback in an unregistered directory refused: %v", err)
	}
	first.reply <- app.PromptResult{FinalText: "Started deploy callback"}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	settled := waitCallbackSettled(t, f.rawBroker, started.Record.ID)
	if settled.State != model.StateSuccess {
		t.Fatalf("callback settled as %s: %s", settled.State, settled.Verdict)
	}

	// A review turn woken by the callback can start the next command.
	wakePrompt := fixtureReceive(t, f.p.sent)
	if pa.WorkCompletionTask(wakePrompt.Turn) != started.Record.ID {
		t.Fatalf("expected work completion wake for %s, got %+v", started.Record.ID, wakePrompt.Turn)
	}
	reviewSession := fixtureReceive(t, f.p.sessions)
	reviewID := fixtureReceive(t, ids)
	followUp, err := startBotCallback(t.Context(), f, reviewID, f.repo, "true")
	if err != nil {
		t.Fatalf("follow-up callback in work review turn refused: %v", err)
	}
	if r := waitCallbackSettled(t, f.rawBroker, followUp.Record.ID); r.State != model.StateSuccess {
		t.Fatalf("follow-up callback settled as %s: %s", r.State, r.Verdict)
	}
	reviewSession.reply <- app.PromptResult{FinalText: "Deploy complete"}
	finishCallbackReview(t, f, ids, b.Key, followUp.Record.ID)
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
}

func finishCallbackReview(t *testing.T, f *hostFixture, ids <-chan string, key pa.BotKey, taskID string) {
	t.Helper()
	if settled := waitCallbackSettled(t, f.rawBroker, taskID); settled.State != model.StateSuccess {
		t.Fatalf("callback %s settled as %s: %s", taskID, settled.State, settled.Verdict)
	}
	wake := fixtureReceive(t, f.p.sent)
	if pa.WorkCompletionTask(wake.Turn) != taskID || wake.Turn.Fence.Key != key {
		t.Fatalf("callback %s did not wake Bot %+v: %+v", taskID, key, wake.Turn)
	}
	fixtureReceive(t, f.p.sessions).reply <- app.PromptResult{FinalText: "Callback verified"}
	fixtureReceive(t, ids)
}

func TestHostBotCallbackInPeerRequestAndCorrelatedReplyTurns(t *testing.T) {
	f := newHostFixture(t)
	ids := installUUIDProvider(f)
	f.start(t)
	f.enable(t)
	bindHostBotAgent(f)

	requester, responder := f.create(t, "requester"), f.create(t, "responder")
	if _, err := f.send(t, requester, "Ask the other Bot to run a callback"); err != nil {
		t.Fatal(err)
	}
	fixtureReceive(t, f.p.sent)
	reqSession := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, ids)
	x, err := reqSession.q.Tools.(NativeWork).MessageBot(t.Context(), pa.BotMessageRequest{
		IdempotencyKey: "peer-callback-check",
		TargetBotID:    responder.Key.BotID,
		Text:           "Please run a callback for me",
	})
	if err != nil {
		t.Fatal(err)
	}
	reqSession.reply <- app.PromptResult{FinalText: "I asked the peer"}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(t.Context(), requester.Key, x.SourceTurnID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	f.h.tickBackgroundTasks(t.Context())

	peerPrompt := fixtureReceive(t, f.p.sent)
	if peerPrompt.Turn.Origin != pa.BotRequestOrigin {
		t.Fatalf("expected BotRequestOrigin, got %q", peerPrompt.Turn.Origin)
	}
	peerSession := fixtureReceive(t, f.p.sessions)
	peerID := fixtureReceive(t, ids)
	peerDir := t.TempDir()
	release := filepath.Join(peerDir, "release")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	peerCaller, _ := f.h.AgentCaller(peerID)
	peerCallback, err := f.rawBroker.Dispatch.StartCallback(t.Context(), dispatchsvc.CallbackRequest{
		TaskID: dispatchsvc.NewUUID(), Intent: dispatchsvc.CallbackIntentHeavy,
		Title: "Run the peer callback", Dir: peerDir, BotBindingID: peerCaller.Fence.BindingID,
		Argv: []string{"sh", "-c", "while [ ! -f release ]; do sleep 0.05; done"},
	})
	if err != nil {
		t.Fatalf("peer request callback refused: %v", err)
	}
	peerSession.reply <- app.PromptResult{FinalText: "Started the callback"}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(t.Context(), responder.Key, peerPrompt.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if settled := waitCallbackSettled(t, f.rawBroker, peerCallback.Record.ID); settled.State != model.StateSuccess {
		t.Fatalf("peer callback settled as %s: %s", settled.State, settled.Verdict)
	}
	review := fixtureReceive(t, f.p.sent)
	if review.Turn.PeerWorkID != peerCallback.Record.ID || review.Turn.Fence.Key != responder.Key {
		t.Fatalf("callback did not wake the responder's peer review: %+v", review.Turn)
	}
	fixtureReceive(t, f.p.sessions).reply <- app.PromptResult{FinalText: "Reviewed the callback"}
	fixtureReceive(t, ids)

	replyPrompt := fixtureReceive(t, f.p.sent)
	if replyPrompt.Turn.Origin != pa.BotReplyOrigin || replyPrompt.Turn.Fence.Key != requester.Key {
		t.Fatalf("expected correlated reply to the requester, got %+v", replyPrompt.Turn)
	}
	replySession := fixtureReceive(t, f.p.sessions)
	replyID := fixtureReceive(t, ids)
	replyCallback, err := startBotCallback(t.Context(), f, replyID, t.TempDir(), "true")
	if err != nil {
		t.Fatalf("correlated reply callback refused: %v", err)
	}
	replySession.reply <- app.PromptResult{FinalText: "Started the follow-up callback"}
	finishCallbackReview(t, f, ids, requester.Key, replyCallback.Record.ID)

	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
}

func TestHostBotCallbackIgnoresDispatchPolicyAndNativePermissionMode(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mode   string
		policy pa.PermissionPolicy
		allow  bool
	}{
		{name: "read-only", mode: "read-only", policy: pa.Ask, allow: true},
		{name: "auto-read", policy: pa.AutoRead, allow: true},
		{name: "dispatch disabled", policy: pa.Ask},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHostFixture(t)
			ids := installUUIDProvider(f)
			f.o.DispatchPolicy = func(context.Context, pa.BotKey) (DispatchPolicy, error) {
				return DispatchPolicy{Allowed: tc.allow}, nil
			}
			f.start(t)
			f.enable(t)
			bindHostBotAgent(f)

			b := f.create(t, "reader")
			s, err := f.h.Service()
			if err != nil {
				t.Fatal(err)
			}
			b, _, err = s.Edit(t.Context(), pa.Command{Key: b.Key, Operation: pa.EditOperation, IdempotencyKey: "set-mode"},
				pa.EditBot{ExpectedVersion: b.Version, Name: b.Name, Appearance: b.Appearance, Instructions: b.Instructions.Text, PermissionPolicy: tc.policy, Mode: tc.mode})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.send(t, b, "Run a callback"); err != nil {
				t.Fatal(err)
			}
			fixtureReceive(t, f.p.sent)
			session := fixtureReceive(t, f.p.sessions)
			sessionID := fixtureReceive(t, ids)
			callback, err := startBotCallback(t.Context(), f, sessionID, t.TempDir(), "true")
			if err != nil {
				t.Fatalf("callback refused: %v", err)
			}
			session.reply <- app.PromptResult{FinalText: "Started the callback"}
			finishCallbackReview(t, f, ids, b.Key, callback.Record.ID)
			fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
		})
	}
}

func TestHostBotCallbackInRoutineTurn(t *testing.T) {
	f := newHostFixture(t)
	ids := installUUIDProvider(f)
	f.start(t)
	f.enable(t)
	bindHostBotAgent(f)

	b := f.create(t, "scheduled")
	if _, err := f.send(t, b, "Save a routine"); err != nil {
		t.Fatal(err)
	}
	fixtureReceive(t, f.p.sent)
	mainSession := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, ids)
	paused := false
	saved, err := mainSession.q.Tools.(app.RoutineTools).Routines(t.Context(), app.RoutineRequest{
		Action:          "save",
		IdempotencyKey:  "save-routine",
		Name:            "Nightly deploy check",
		Instruction:     "Run a check",
		IntervalSeconds: 3600,
		TimeoutSeconds:  60,
		Enabled:         &paused,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mainSession.q.Tools.(app.RoutineTools).Routines(t.Context(), app.RoutineRequest{
		Action:         "test",
		IdempotencyKey: "run-routine",
		ID:             saved.ID,
	}); err != nil {
		t.Fatal(err)
	}
	mainSession.reply <- app.PromptResult{FinalText: "Saved"}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	if err := f.h.engine.Routines.TickRoutines(t.Context(), b.Key); err != nil {
		t.Fatal(err)
	}
	routinePrompt := fixtureReceive(t, f.p.sent)
	if routinePrompt.Turn.RoutineRunID == "" {
		t.Fatalf("expected routine turn, got %+v", routinePrompt.Turn)
	}
	routineSession := fixtureReceive(t, f.p.sessions)
	routineID := fixtureReceive(t, ids)
	callback, err := startBotCallback(t.Context(), f, routineID, t.TempDir(), "true")
	if err != nil {
		t.Fatalf("routine callback refused: %v", err)
	}
	routineSession.reply <- app.PromptResult{FinalText: "Routine done"}
	finishCallbackReview(t, f, ids, routineSession.q.Bot.Key, callback.Record.ID)
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
}

// Simulates a dev-install daemon restart using an actual heavy callback and
// two separate SQLite store handles (boot #1 closed before boot #2 opens):
//  1. The heavy callback runs without CLAWDLINE_BOT_NATIVE_PROCESS, receives
//     the accepting daemon's fixed target env, and survives boot #1 shutdown.
//  2. The Bot's interrupted turn is recovered and resumed on boot #2.
//  3. After boot #1's store is closed, only boot #2's broker settles the
//     finished heavy callback via Beat() and wakes the Bot with no manual
//     outbox edits.
func TestHostBotTurnAndCallbackSurviveDevInstallRestart(t *testing.T) {
	f := newHostFixture(t)
	stateDir := t.TempDir()
	st1, err := hoststore.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.Close(); err != nil {
		t.Fatal(err)
	}
	f.st = st1
	f.o.Database = st1.ProjectAssistantDatabase()
	taskDir := t.TempDir()
	b1 := f.broker(t, taskDir)
	b1.Bots.CallbackDaemonEnv = func() map[string]string {
		return map[string]string{
			"CLAWDLINE_NEXT_DIR":          stateDir,
			"CLAWDLINE_NEXT_INSTALL_ROOT": "/custom/install-root",
			"CLAWDLINE_NEXT_PORT":         "17727",
			"XDG_DATA_HOME":               "/custom/xdg-data",
		}
	}
	f.setBroker(b1)
	ids := installUUIDProvider(f)
	f.start(t)
	f.enable(t)
	bindHostBotAgent(f)

	b := f.create(t, "release-bot")
	firstReceipt, err := f.send(t, b, "Install dev build for HEAD")
	if err != nil {
		t.Fatal(err)
	}
	fixtureReceive(t, f.p.sent)
	fixtureReceive(t, f.p.sessions)
	firstID := fixtureReceive(t, ids)

	startedFile := filepath.Join(f.repo, "callback-started")
	release := filepath.Join(f.repo, "after-restart")
	marker := filepath.Join(f.repo, "callback-env-check")
	script := `if [ -n "${` + config.BotNativeProcessEnv + `:-}" ]; then exit 99; fi; ` +
		`printf '%s|%s|%s|%s\n' "${CLAWDLINE_NEXT_DIR:-}" "${CLAWDLINE_NEXT_INSTALL_ROOT:-}" "${CLAWDLINE_NEXT_PORT:-}" "${XDG_DATA_HOME:-}" > '` + startedFile + `'; ` +
		`while [ ! -f '` + release + `' ]; do sleep 0.05; done; echo ok > '` + marker + `'`
	firstCaller, _ := f.h.AgentCaller(firstID)
	started, err := b1.Dispatch.StartCallback(t.Context(), dispatchsvc.CallbackRequest{
		TaskID:         dispatchsvc.NewUUID(),
		Intent:         dispatchsvc.CallbackIntentHeavy,
		Title:          "Install dev build abcdef1",
		Argv:           []string{"sh", "-c", script},
		Dir:            f.repo,
		Env:            map[string]string{"PATH": os.Getenv("PATH"), "HOME": os.Getenv("HOME")},
		TimeoutMinutes: 30,
		BotBindingID:   firstCaller.Fence.BindingID,
	})
	if err != nil {
		t.Fatalf("heavy dev-install callback refused: %v", err)
	}
	// Wait until the heavy callback's async start goroutine has launched the
	// detached process and recorded its PID before stopping boot #1.
	startDeadline := time.Now().Add(10 * time.Second)
	for {
		raw, readErr := os.ReadFile(startedFile)
		rec, _, recErr := b1.Ledger.Record(context.Background(), started.Record.ID)
		if readErr == nil && strings.TrimSpace(string(raw)) != "" && recErr == nil && rec.Callback != nil && rec.Callback.PID > 0 {
			wantEnv := stateDir + "|/custom/install-root|17727|/custom/xdg-data"
			if strings.TrimSpace(string(raw)) != wantEnv {
				t.Fatalf("callback target env = %q, want %q", strings.TrimSpace(string(raw)), wantEnv)
			}
			break
		}
		if time.Now().After(startDeadline) {
			t.Fatal("heavy callback process did not start before restart")
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Planned daemon restart: shut down boot #1's Host and close boot #1's
	// SQLite store so boot #1 cannot settle anything after restart.
	if err := f.h.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := st1.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := hoststore.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	f.st = st2
	f.o.Database = st2.ProjectAssistantDatabase()
	restartedBroker := f.broker(t, taskDir)
	f.setBroker(restartedBroker)
	f.start(t)
	f.enable(t)
	bindHostBotAgent(f)

	// 1. The Bot's interrupted turn resumes on boot #2.
	resumedPrompt := fixtureReceive(t, f.p.sent)
	if resumedPrompt.Turn.ID != firstReceipt.ResourceID || !strings.Contains(resumedPrompt.Text, "Clawdline restarted") {
		t.Fatalf("interrupted Bot turn did not resume: id=%s text=%q", resumedPrompt.Turn.ID, resumedPrompt.Text)
	}
	resumedSession := fixtureReceive(t, f.p.sessions)
	resumedID := fixtureReceive(t, ids)
	recoveryCallback, err := startBotCallback(t.Context(), f, resumedID, t.TempDir(), "true")
	if err != nil {
		t.Fatalf("restart-recovery callback refused: %v", err)
	}
	resumedSession.reply <- app.PromptResult{FinalText: "Resumed after restart, waiting for callback"}
	finishCallbackReview(t, f, ids, b.Key, recoveryCallback.Record.ID)
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	x, err := f.h.store.Export(context.Background(), b.Key)
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range x.Turns {
		if turn.ID == firstReceipt.ResourceID && turn.State != pa.TurnSucceeded {
			t.Fatalf("resumed turn ended as %s", turn.State)
		}
	}

	// 2. Release the detached heavy callback after restart; boot #2's Pass()
	// alone settles it (st1 is closed, st2.OwnerGone(st1.Owner()) is true) and
	// wakes Host #2 with no manual outbox edits.
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		_ = restartedBroker.Beat.Pass(context.Background())
		rec, _, recErr := restartedBroker.Ledger.Record(context.Background(), started.Record.ID)
		if recErr == nil && rec.State.Terminal() {
			if rec.State != model.StateSuccess {
				t.Fatalf("callback settled after restart as %s: %s", rec.State, rec.Verdict)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("callback did not settle after restart (state=%s)", rec.State)
		}
		time.Sleep(50 * time.Millisecond)
	}
	raw, err := os.ReadFile(marker)
	if err != nil || strings.TrimSpace(string(raw)) != "ok" {
		t.Fatalf("callback did not run cleanly after restart: %q %v", string(raw), err)
	}

	wakePrompt := fixtureReceive(t, f.p.sent)
	if pa.WorkCompletionTask(wakePrompt.Turn) != started.Record.ID {
		t.Fatalf("expected completion wake for %s after restart, got %+v", started.Record.ID, wakePrompt.Turn)
	}
	fixtureReceive(t, f.p.sessions).reply <- app.PromptResult{FinalText: "Dev install completed"}
	fixtureReceive(t, ids)
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
}
