//go:build darwin || linux

package projectassistanthost

import (
	"context"
	"errors"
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

type uuidSessionProvider struct {
	base app.Provider
	ids  chan string
}

func (p *uuidSessionProvider) Capabilities(ctx context.Context, b pa.Bot) (pa.Capabilities, error) {
	return p.base.Capabilities(ctx, b)
}

func (p *uuidSessionProvider) Open(ctx context.Context, q app.OpenRequest, emit func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
	s, err := p.base.Open(ctx, q, emit)
	if err != nil {
		return nil, err
	}
	id := q.Binding.NativeSessionID
	if !q.Resume || id == "" {
		id = dispatchsvc.NewUUID()
	}
	p.ids <- id
	return &uuidProviderSession{ProviderSession: s, id: id}, nil
}

type uuidProviderSession struct {
	app.ProviderSession
	id string
}

func (s *uuidProviderSession) SessionID() string { return s.id }

func installUUIDProvider(f *hostFixture) chan string {
	ids := make(chan string, 16)
	base := f.o.Provider
	f.o.Provider = func() (app.Provider, error) {
		p, err := base()
		if err != nil {
			return nil, err
		}
		return &uuidSessionProvider{base: p, ids: ids}, nil
	}
	return ids
}

func bindHostBotAgent(f *hostFixture) {
	f.o.Broker.Bots.BotHost = &botsvc.BotLifecycleHostFuncs[brokerstate.Record]{
		OnBotAgent: func(_ context.Context, conversationID string) (botsvc.BotCaller, bool) {
			bot, ok := f.h.AgentCaller(conversationID)
			if !ok {
				return botsvc.BotCaller{}, false
			}
			return botsvc.BotCaller{
				Key:         bot.Key,
				Name:        bot.Name,
				Assistant:   bot.Assistant,
				Directory:   bot.Directory,
				PeerRequest: bot.PeerRequest,
				Fence:       bot.Fence,
				TurnID:      bot.TurnID,
				TurnAlive:   bot.TurnAlive,
				Dispatch:    bot.Dispatch,
			}, true
		},
	}
}

func brokerRefusalCode(err error) string {
	var ref model.Refusal
	if errors.As(err, &ref) {
		return ref.Code
	}
	return ""
}

func startBotCallback(ctx context.Context, b *orchestrator.Broker, sessionID, dir string, argv ...string) (dispatchsvc.Dispatched, error) {
	return b.Dispatch.StartCallback(ctx, dispatchsvc.CallbackRequest{
		TaskID:         dispatchsvc.NewUUID(),
		Title:          "Run Bot callback task",
		Argv:           argv,
		Dir:            dir,
		Env:            map[string]string{"PATH": os.Getenv("PATH"), "HOME": os.Getenv("HOME")},
		TimeoutMinutes: 5,
		Root:           model.RootRef{SessionID: sessionID, Assistant: "codex"},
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

func TestHostBotCallbackAllowedWhenPersonStartedAndGranted(t *testing.T) {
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

	// Cross-Project directory is refused before creating any task.
	otherDir := t.TempDir()
	if _, err := startBotCallback(t.Context(), f.o.Broker, firstID, otherDir, "true"); brokerRefusalCode(err) != "bot_callback_cross_project_refused" {
		t.Fatalf("cross-project callback got %v, want bot_callback_cross_project_refused", err)
	}

	// Same-Project callback succeeds and wakes the Bot with a review turn.
	release := filepath.Join(f.repo, "deploy-done")
	started, err := startBotCallback(t.Context(), f.o.Broker, firstID, f.repo,
		"sh", "-c", "while [ ! -f '"+release+"' ]; do sleep 0.05; done")
	if err != nil {
		t.Fatalf("person-started granted Bot callback refused: %v", err)
	}
	first.reply <- app.PromptResult{FinalText: "Started deploy callback"}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	settled := waitCallbackSettled(t, f.o.Broker, started.Record.ID)
	if settled.State != model.StateSuccess {
		t.Fatalf("callback settled as %s: %s", settled.State, settled.Verdict)
	}

	// The Bot wakes for the work-completion review turn, and that review turn
	// traces back to the person-started turn so a follow-up callback (e.g.
	// deploy after dev install) is also allowed.
	wakePrompt := fixtureReceive(t, f.p.sent)
	if pa.WorkCompletionTask(wakePrompt.Turn) != started.Record.ID {
		t.Fatalf("expected work completion wake for %s, got %+v", started.Record.ID, wakePrompt.Turn)
	}
	reviewSession := fixtureReceive(t, f.p.sessions)
	reviewID := fixtureReceive(t, ids)
	followUp, err := startBotCallback(t.Context(), f.o.Broker, reviewID, f.repo, "true")
	if err != nil {
		t.Fatalf("follow-up callback in person-chained review turn refused: %v", err)
	}
	if r := waitCallbackSettled(t, f.o.Broker, followUp.Record.ID); r.State != model.StateSuccess {
		t.Fatalf("follow-up callback settled as %s: %s", r.State, r.Verdict)
	}
	reviewSession.reply <- app.PromptResult{FinalText: "Deploy complete"}
	// Drain the second callback's review wake cleanly.
	secondWake := fixtureReceive(t, f.p.sent)
	if pa.WorkCompletionTask(secondWake.Turn) == followUp.Record.ID {
		fixtureReceive(t, f.p.sessions).reply <- app.PromptResult{FinalText: "Verified"}
		fixtureReceive(t, ids)
	}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
}

func TestHostBotCallbackRefusedInPeerBotRequestTurn(t *testing.T) {
	f := newHostFixture(t)
	ids := installUUIDProvider(f)
	f.start(t)
	f.enable(t)
	bindHostBotAgent(f)

	requester := f.create(t, "requester")
	responder := f.create(t, "responder")
	if _, err := f.send(t, requester, "Ask responder to install dev"); err != nil {
		t.Fatal(err)
	}
	fixtureReceive(t, f.p.sent)
	reqSession := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, ids)
	tools := reqSession.q.Tools.(NativeWork)

	exchangeDone := make(chan error, 1)
	go func() {
		_, err := tools.MessageBot(context.Background(), pa.BotMessageRequest{
			IdempotencyKey: "peer-callback-check",
			TargetBotID:    responder.Key.BotID,
			Text:           "Please run a callback for me",
		})
		exchangeDone <- err
	}()

	peerPrompt := fixtureReceive(t, f.p.sent)
	if peerPrompt.Turn.Origin != pa.BotRequestOrigin {
		t.Fatalf("expected BotRequestOrigin, got %q", peerPrompt.Turn.Origin)
	}
	peerSession := fixtureReceive(t, f.p.sessions)
	peerID := fixtureReceive(t, ids)
	if _, err := startBotCallback(t.Context(), f.o.Broker, peerID, f.repo, "true"); brokerRefusalCode(err) != "bot_callback_peer_request_refused" {
		t.Fatalf("peer Bot request callback got %v, want bot_callback_peer_request_refused", err)
	}

	peerSession.reply <- app.PromptResult{FinalText: "Cannot run callbacks on a peer request"}
	if err := <-exchangeDone; err != nil {
		t.Fatalf("message_bot failed: %v", err)
	}
	reqSession.reply <- app.PromptResult{FinalText: "Understood"}
	// Drain the requester's peer-reply turn if queued.
	select {
	case replyPrompt := <-f.p.sent:
		if replyPrompt.Turn.Origin == pa.BotReplyOrigin {
			fixtureReceive(t, f.p.sessions).reply <- app.PromptResult{FinalText: "Noted"}
			fixtureReceive(t, ids)
		}
	case <-time.After(200 * time.Millisecond):
	}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
}

func TestHostBotCallbackRefusedWithoutGrantAndInRoutines(t *testing.T) {
	t.Run("read-only mode refused", func(t *testing.T) {
		f := newHostFixture(t)
		ids := installUUIDProvider(f)
		f.start(t)
		f.enable(t)
		bindHostBotAgent(f)

		b := f.create(t, "reader")
		s, err := f.h.Service()
		if err != nil {
			t.Fatal(err)
		}
		b, _, err = s.Edit(t.Context(), pa.Command{Key: b.Key, Operation: pa.EditOperation, IdempotencyKey: "set-readonly"},
			pa.EditBot{ExpectedVersion: b.Version, Name: b.Name, Appearance: b.Appearance, Instructions: b.Instructions.Text, PermissionPolicy: pa.Ask, Mode: "read-only"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.send(t, b, "Try a callback"); err != nil {
			t.Fatal(err)
		}
		fixtureReceive(t, f.p.sent)
		sess := fixtureReceive(t, f.p.sessions)
		sessID := fixtureReceive(t, ids)
		if _, err := startBotCallback(t.Context(), f.o.Broker, sessID, f.repo, "true"); brokerRefusalCode(err) != "bot_callback_not_granted" {
			t.Fatalf("read-only Bot callback got %v, want bot_callback_not_granted", err)
		}
		sess.reply <- app.PromptResult{FinalText: "Refused"}
		fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
	})

	t.Run("auto_read policy refused", func(t *testing.T) {
		f := newHostFixture(t)
		ids := installUUIDProvider(f)
		f.start(t)
		f.enable(t)
		bindHostBotAgent(f)

		b := f.create(t, "autoread")
		s, err := f.h.Service()
		if err != nil {
			t.Fatal(err)
		}
		b, _, err = s.Edit(t.Context(), pa.Command{Key: b.Key, Operation: pa.EditOperation, IdempotencyKey: "set-autoread"},
			pa.EditBot{ExpectedVersion: b.Version, Name: b.Name, Appearance: b.Appearance, Instructions: b.Instructions.Text, PermissionPolicy: pa.AutoRead})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.send(t, b, "Try a callback"); err != nil {
			t.Fatal(err)
		}
		fixtureReceive(t, f.p.sent)
		sess := fixtureReceive(t, f.p.sessions)
		sessID := fixtureReceive(t, ids)
		if _, err := startBotCallback(t.Context(), f.o.Broker, sessID, f.repo, "true"); brokerRefusalCode(err) != "bot_callback_not_granted" {
			t.Fatalf("auto_read Bot callback got %v, want bot_callback_not_granted", err)
		}
		sess.reply <- app.PromptResult{FinalText: "Refused"}
		fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
	})

	t.Run("dispatch policy disabled refused", func(t *testing.T) {
		f := newHostFixture(t)
		ids := installUUIDProvider(f)
		f.o.DispatchPolicy = func(context.Context, pa.BotKey) (DispatchPolicy, error) {
			return DispatchPolicy{Allowed: false}, nil
		}
		f.start(t)
		f.enable(t)
		bindHostBotAgent(f)

		b := f.create(t, "ungranted")
		if _, err := f.send(t, b, "Try a callback"); err != nil {
			t.Fatal(err)
		}
		fixtureReceive(t, f.p.sent)
		sess := fixtureReceive(t, f.p.sessions)
		sessID := fixtureReceive(t, ids)
		if _, err := startBotCallback(t.Context(), f.o.Broker, sessID, f.repo, "true"); brokerRefusalCode(err) != "bot_callback_not_granted" {
			t.Fatalf("ungranted Bot callback got %v, want bot_callback_not_granted", err)
		}
		sess.reply <- app.PromptResult{FinalText: "Refused"}
		fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
	})

	t.Run("routine turn without grant refused", func(t *testing.T) {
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
		if _, err := startBotCallback(t.Context(), f.o.Broker, routineID, f.repo, "true"); brokerRefusalCode(err) != "bot_callback_routine_refused" {
			t.Fatalf("routine callback got %v, want bot_callback_routine_refused", err)
		}
		routineSession.reply <- app.PromptResult{FinalText: "Routine done"}
		fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
	})
}

func TestHostBotCallbackSteeredPeerReplyAllowedWhileUnsteeredRefused(t *testing.T) {
	f := newHostFixture(t)
	h := &Host{}
	key := pa.BotKey{MachineID: "source", BotID: "bot"}
	fence := pa.Fence{Key: key, Project: f.scope, ConversationID: "chat-1", BindingID: "bind-1", Generation: 1}
	replyTurn := pa.Turn{ID: "reply-turn", Fence: fence, Origin: pa.BotReplyOrigin, State: pa.TurnRunning}

	// Unsteered peer reply has no person message and stays refused.
	if ok, reason := h.callbackTurnProvenance(t.Context(), replyTurn, []pa.Turn{replyTurn}, nil, false); ok || reason != "callback_peer_request" {
		t.Fatalf("unsteered peer reply got ok=%v reason=%q, want false/callback_peer_request", ok, reason)
	}
	// Once the person steers into the reply turn with Send now, PersonMessageIDs
	// upgrades that turn and allows starting a callback.
	steered := pa.Turn{ID: "steer-turn", Fence: fence, Origin: pa.UserOrigin, MessageID: "msg-person", JoinedTurnID: replyTurn.ID, State: pa.TurnSucceeded}
	if ok, reason := h.callbackTurnProvenance(t.Context(), replyTurn, []pa.Turn{replyTurn, steered}, nil, false); !ok || reason != "" {
		t.Fatalf("steered peer reply got ok=%v reason=%q, want true/empty", ok, reason)
	}
	// A pure peer-Bot request remains refused even if anything joins it.
	peerReq := pa.Turn{ID: "peer-req", Fence: fence, Origin: pa.BotRequestOrigin, State: pa.TurnRunning}
	peerSteer := pa.Turn{ID: "peer-steer", Fence: fence, Origin: pa.UserOrigin, MessageID: "msg-person-2", JoinedTurnID: peerReq.ID, State: pa.TurnSucceeded}
	if ok, reason := h.callbackTurnProvenance(t.Context(), peerReq, []pa.Turn{peerReq, peerSteer}, nil, false); ok || reason != "callback_peer_request" {
		t.Fatalf("peer request got ok=%v reason=%q, want false/callback_peer_request", ok, reason)
	}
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
	f.o.Broker = b1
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
	started, err := b1.Dispatch.StartCallback(t.Context(), dispatchsvc.CallbackRequest{
		TaskID:         dispatchsvc.NewUUID(),
		Intent:         dispatchsvc.CallbackIntentHeavy,
		Title:          "Install dev build abcdef1",
		Argv:           []string{"sh", "-c", script},
		Dir:            f.repo,
		Env:            map[string]string{"PATH": os.Getenv("PATH"), "HOME": os.Getenv("HOME")},
		TimeoutMinutes: 30,
		Root:           model.RootRef{SessionID: firstID, Assistant: "codex"},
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
	f.o.Broker = restartedBroker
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
	// A restart-recovery turn runs read-only and refuses starting new callbacks.
	if _, err := startBotCallback(t.Context(), f.o.Broker, resumedID, f.repo, "true"); brokerRefusalCode(err) != "bot_callback_restart_recovery_refused" {
		t.Fatalf("restart-recovery turn callback got %v, want bot_callback_restart_recovery_refused", err)
	}
	resumedSession.reply <- app.PromptResult{FinalText: "Resumed after restart, waiting for callback"}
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
