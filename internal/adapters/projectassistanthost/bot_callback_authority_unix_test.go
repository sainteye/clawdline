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

	"github.com/sainteye/clawdline/internal/app/orchestrator"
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
		id = orchestrator.NewUUID()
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
	f.o.Broker.BotAgent = func(_ context.Context, conversationID string) (orchestrator.BotCaller, bool) {
		bot, ok := f.h.AgentCaller(conversationID)
		if !ok {
			return orchestrator.BotCaller{}, false
		}
		return orchestrator.BotCaller{
			Key:         bot.Key,
			Name:        bot.Name,
			Assistant:   bot.Assistant,
			Directory:   bot.Directory,
			PeerRequest: bot.PeerRequest,
			Dispatch:    bot.Dispatch,
		}, true
	}
}

func brokerRefusalCode(err error) string {
	var ref orchestrator.Refusal
	if errors.As(err, &ref) {
		return ref.Code
	}
	return ""
}

func startBotCallback(ctx context.Context, b *orchestrator.Broker, sessionID, dir string, argv ...string) (orchestrator.Dispatched, error) {
	return b.StartCallback(ctx, orchestrator.CallbackRequest{
		TaskID:         orchestrator.NewUUID(),
		Title:          "Run Bot callback task",
		Argv:           argv,
		Dir:            dir,
		Env:            map[string]string{"PATH": os.Getenv("PATH"), "HOME": os.Getenv("HOME")},
		TimeoutMinutes: 5,
		Root:           orchestrator.RootRef{SessionID: sessionID, Assistant: "codex"},
	})
}

func waitCallbackSettled(t *testing.T, b *orchestrator.Broker, id string) orchestrator.Record {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		r, _, err := b.Record(context.Background(), id)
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
	if settled.State != orchestrator.StateSuccess {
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
	if r := waitCallbackSettled(t, f.o.Broker, followUp.Record.ID); r.State != orchestrator.StateSuccess {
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

		if err := f.h.engine.TickRoutines(t.Context(), b.Key); err != nil {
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

// Simulates a dev-install daemon restart while a Bot's person-started turn and
// its detached dev-install callback are both in flight:
//  1. The callback runs without CLAWDLINE_BOT_NATIVE_PROCESS and survives the
//     daemon shutdown/restart.
//  2. The Bot's interrupted turn is recovered and resumed on the new daemon.
//  3. After the restart, the new daemon settles the finished callback and wakes
//     the Bot with the result.
func TestHostBotTurnAndCallbackSurviveDevInstallRestart(t *testing.T) {
	f := newHostFixture(t)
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

	release := filepath.Join(f.repo, "after-restart")
	marker := filepath.Join(f.repo, "callback-env-check")
	script := `if [ -n "${` + config.BotNativeProcessEnv + `:-}" ]; then exit 99; fi; ` +
		`while [ ! -f '` + release + `' ]; do sleep 0.05; done; echo ok > '` + marker + `'`
	started, err := startBotCallback(t.Context(), f.o.Broker, firstID, f.repo, "sh", "-c", script)
	if err != nil {
		t.Fatalf("dev-install callback refused: %v", err)
	}

	// Planned daemon restart while both the Bot turn and the callback are active.
	if err := f.h.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	restartedBroker := f.broker(t, f.o.Broker.Dir)
	f.o.Broker = restartedBroker
	f.start(t)
	f.enable(t)
	bindHostBotAgent(f)

	// 1. The Bot's interrupted turn resumes on the new daemon.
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

	// 2. Release the detached callback after the restart; the new daemon's beat
	// adopts/settles it and wakes the Bot with the completion result.
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		_ = restartedBroker.Beat()
		rec, _, recErr := restartedBroker.Record(context.Background(), started.Record.ID)
		if recErr == nil && rec.State.Terminal() {
			if rec.State != orchestrator.StateSuccess {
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
	// In-process old broker goroutines may race Beat() and defer the completion
	// outbox row against the closed Host #1; recover deferred effects on the
	// restarted broker until the completion wake arrives on Host #2.
	wakeDeadline := time.Now().Add(10 * time.Second)
	var wakePrompt app.PromptRequest
	for woke := false; !woke; {
		select {
		case wakePrompt = <-f.p.sent:
			woke = true
		default:
			if time.Now().After(wakeDeadline) {
				t.Fatalf("Bot was not woken after restart for callback %s", started.Record.ID)
			}
			if _, err := f.o.Database.Exec("UPDATE outbox SET started_at = ? WHERE kind = ? AND subject = ? AND state != 'done'",
				time.Now().Add(-time.Hour).Unix(), orchestrator.EffectAssistantWorkCompleted, started.Record.ID); err != nil {
				t.Fatal(err)
			}
			restartedBroker.RecoverEffects(context.Background())
			time.Sleep(50 * time.Millisecond)
		}
	}
	if pa.WorkCompletionTask(wakePrompt.Turn) != started.Record.ID {
		t.Fatalf("expected completion wake for %s after restart, got %+v", started.Record.ID, wakePrompt.Turn)
	}
	fixtureReceive(t, f.p.sessions).reply <- app.PromptResult{FinalText: "Dev install completed"}
	fixtureReceive(t, ids)
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
}
