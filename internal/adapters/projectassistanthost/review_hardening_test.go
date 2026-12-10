package projectassistanthost

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	board "github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestRestartReadOnlyEnforcementCoversBothRecoveryPaths(t *testing.T) {
	assertRestartReadOnlyTools := func(t *testing.T, f *hostFixture, key pa.BotKey, turn pa.Turn, tools NativeWork, taskID string) {
		t.Helper()
		if !tools.restartReadOnly {
			t.Fatalf("expected restartReadOnly=true for turn %+v", turn)
		}
		if slices.Contains(tools.scope.actor.Operations, pa.DispatchWork) {
			t.Fatalf("restart recovery actor must not hold DispatchWork: %+v", tools.scope.actor.Operations)
		}
		if !slices.Contains(tools.scope.actor.Operations, pa.ReadWork) {
			t.Fatalf("restart recovery actor should keep ReadWork: %+v", tools.scope.actor.Operations)
		}
		if ok, reason := f.h.callbackTurnProvenance(t.Context(), turn, []pa.Turn{turn}, nil, false); ok || reason != "callback_restart_recovery" {
			t.Fatalf("callbackTurnProvenance(%+v) = (%v, %q), want (false, callback_restart_recovery)", turn, ok, reason)
		}
		for _, visible := range []string{"work_status", "read_memory", "search_memory", "list_artifacts"} {
			if !tools.ToolVisible(visible) {
				t.Errorf("read-only tool %q should be visible in restartReadOnly mode", visible)
			}
		}
		for _, hidden := range []string{"dispatch_work", "edit_memory", "message_work", "send_message", "notify_person", "message_bot", "save_routine"} {
			if tools.ToolVisible(hidden) {
				t.Errorf("mutating tool %q should be hidden in restartReadOnly mode", hidden)
			}
		}

		countActivities := func() int {
			x, err := f.h.store.Export(t.Context(), key)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, ev := range x.Events {
				if ev.Trace != nil && ev.Trace.TurnID == turn.ID && ev.Trace.Category == "tool_activity" {
					n++
				}
			}
			return n
		}
		beforeActivities := countActivities()

		checkRefused := func(name string, err error, wantField string) {
			t.Helper()
			var typed *pa.Failure
			if !errors.As(err, &typed) || typed.Code != pa.Disabled || typed.Field != wantField {
				t.Fatalf("%s on restartReadOnly turn got %v, want pa_disabled/%s", name, err, wantField)
			}
		}
		_, err := tools.Dispatch(t.Context(), "disp-1", "Title", "Brief", nil)
		checkRefused("Dispatch", err, "native_work")
		err = tools.EditMemory(t.Context(), "mem-1", app.MemoryEdit{Append: "should not write"})
		checkRefused("EditMemory", err, "native_memory")
		_, err = tools.MessageWork(t.Context(), "task-1", "hello", "key-msg")
		checkRefused("MessageWork", err, "native_work")
		_, err = tools.CloseWork(t.Context(), "task-1", 1)
		checkRefused("CloseWork", err, "native_work")
		_, err = tools.CancelWork(t.Context(), "task-1", "stop", "key-cancel")
		checkRefused("CancelWork", err, "native_work")
		err = tools.SendMessage(t.Context(), "send-1", "should not send")
		checkRefused("SendMessage", err, "native_work")
		err = tools.NotifyPerson(t.Context(), "notify-1", "should not notify")
		checkRefused("NotifyPerson", err, "native_work")

		if after := countActivities(); after != beforeActivities {
			t.Fatalf("refused mutating tools recorded tool_activity: before=%d after=%d", beforeActivities, after)
		}

		// Read-only tools remain callable.
		if _, err := tools.Memory(t.Context()); err != nil {
			t.Fatalf("read-only Memory failed on restart recovery turn: %v", err)
		}
		if taskID != "" {
			if read, err := tools.Status(t.Context(), taskID); err != nil || read.TaskID != taskID {
				t.Fatalf("read-only Status(%s) failed: %+v %v", taskID, read, err)
			}
		}
	}

	t.Run("in_place_restart_attempts_gt_0_preserves_peer_request", func(t *testing.T) {
		f := newHostFixture(t)
		f.start(t)
		f.enable(t)
		from := f.create(t, "Requester")
		target := f.create(t, "Specialist")
		_, exchange := beginPeerPilotWork(t, f, from, target)
		if err := f.h.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.setBroker(f.broker(t, f.rawBroker.Ledger.Dir))
		f.start(t)
		f.enable(t)
		if err := f.h.Recover(t.Context(), target.Key); err != nil {
			t.Fatal(err)
		}
		recovery := fixtureReceive(t, f.p.sessions)
		prompt := fixtureReceive(t, f.p.sent)
		if prompt.Turn.ID != exchange.RequestTurnID || prompt.Turn.RestartAttempts != 1 || !recovery.q.RestartReadOnly {
			t.Fatalf("expected RestartAttempts==1 recovery turn, got %+v", prompt.Turn)
		}
		tools := recovery.q.Tools.(NativeWork)
		if !tools.peerRequest {
			t.Fatal("restartReadOnly BotRequestOrigin turn dropped peerRequest")
		}
		caller, ok := f.h.AgentCaller(recovery.SessionID())
		if !ok || !caller.PeerRequest {
			t.Fatalf("AgentCaller(%q) = (%+v, %v), want PeerRequest=true", recovery.SessionID(), caller, ok)
		}
		assertRestartReadOnlyTools(t, f, target.Key, prompt.Turn, tools, "")
	})

	t.Run("runtime_resume_host_notice_with_zero_restart_attempts", func(t *testing.T) {
		n := startNative(t, nil)
		f, ctx := n.f, t.Context()
		firstSession := fixtureReceive(t, f.p.sessions)
		link, err := n.tools.DispatchWithCompletion(ctx, "review-before-restart", "Review work", "Inspect result.", []string{}, "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		// Finish the initial turn cleanly so the work-completion review turn runs next.
		firstSession.reply <- app.PromptResult{FinalText: "Dispatched."}
		fixtureEventually(t, func() bool {
			turn, err := f.h.store.Turn(ctx, n.bot.Key, n.prompt.Turn.ID)
			return err == nil && turn.State == pa.TurnSucceeded
		})
		settled, err := f.rawBroker.Dispatch.Settle(ctx, link.TaskID, model.StateSuccess, "", &taskdir.Result{Status: "success", Summary: "Done."})
		if err != nil {
			t.Fatal(err)
		}
		if err := completeWork(ctx, f.h, orchestrator.AssistantWorkSnapshotOf(settled)); err != nil {
			t.Fatal(err)
		}
		// Wait until the HostNoticeOrigin work-review turn starts running.
		_ = fixtureReceive(t, f.p.sessions)
		reviewPrompt := fixtureReceive(t, f.p.sent)
		if pa.WorkCompletionTask(reviewPrompt.Turn) != link.TaskID {
			t.Fatalf("expected work completion review turn, got %+v", reviewPrompt.Turn)
		}
		// Interrupt the running work-review turn via daemon restart; Recover will
		// create a runtime-resume-* HostNoticeOrigin turn with RestartAttempts == 0.
		if err := f.h.Close(ctx); err != nil {
			t.Fatal(err)
		}
		f.setBroker(f.broker(t, f.rawBroker.Ledger.Dir))
		f.o.NativeWork = nil
		f.start(t)
		f.enable(t)
		recovery := fixtureReceive(t, f.p.sessions)
		resumed := fixtureReceive(t, f.p.sent)
		if resumed.Turn.RestartAttempts != 0 || pa.RestartSourceTurn(resumed.Turn) != reviewPrompt.Turn.ID || !recovery.q.RestartReadOnly {
			t.Fatalf("expected runtime-resume-* turn with RestartAttempts==0, got turn=%+v restartReadOnly=%v", resumed.Turn, recovery.q.RestartReadOnly)
		}
		tools := recovery.q.Tools.(NativeWork)
		assertRestartReadOnlyTools(t, f, n.bot.Key, resumed.Turn, tools, link.TaskID)
	})
}

type stubLoginProfiles struct {
	closed atomic.Int64
}

func (s *stubLoginProfiles) List(context.Context, pa.Agent) ([]pa.LoginProfile, error) {
	return nil, nil
}
func (s *stubLoginProfiles) Apply(context.Context, pa.LoginProfileAction, func(context.Context) error) (pa.LoginProfile, error) {
	return pa.LoginProfile{}, nil
}
func (s *stubLoginProfiles) WithSelection(_ context.Context, _ pa.Bot, fn func() error) error {
	return fn()
}
func (s *stubLoginProfiles) Acquire(context.Context, pa.Bot) ([]string, func(), error) {
	return nil, func() {}, nil
}
func (s *stubLoginProfiles) Quarantine(context.Context, pa.Bot) error { return nil }
func (s *stubLoginProfiles) Suspend(context.Context) error            { return nil }
func (s *stubLoginProfiles) Close(context.Context) error {
	s.closed.Add(1)
	return nil
}

func TestUninitializedHostStoreAccessorsDoNotPanic(t *testing.T) {
	f := newHostFixture(t)
	f.start(t) // Fresh default-off Host: h.store == nil.
	if f.h.store != nil {
		t.Fatal("expected nil store on uninitialized default-off Host")
	}

	rests, err := f.h.AgentRests(t.Context())
	if err != nil || rests == nil || len(rests) != 0 {
		t.Fatalf("AgentRests on uninitialized Host = (%v, %v), want ([], nil)", rests, err)
	}
	if settled := f.h.WorkReviewSettled(t.Context(), pa.WorkLink{TaskID: "task-1"}, false); settled {
		t.Fatal("WorkReviewSettled on uninitialized Host should be false")
	}
	if policy, ok := f.h.ComputerBotPolicy("bot-1"); ok || policy.Enabled {
		t.Fatalf("ComputerBotPolicy on uninitialized Host = (%+v, %v), want (zero, false)", policy, ok)
	}

	var nilHost *Host
	if rests, err := nilHost.AgentRests(t.Context()); err != nil || len(rests) != 0 {
		t.Fatalf("AgentRests on nil Host = (%v, %v), want ([], nil)", rests, err)
	}
	if nilHost.WorkReviewSettled(t.Context(), pa.WorkLink{TaskID: "task-1"}, false) {
		t.Fatal("WorkReviewSettled on nil Host should be false")
	}
	if _, ok := nilHost.ComputerBotPolicy("bot-1"); ok {
		t.Fatal("ComputerBotPolicy on nil Host should be false")
	}
}

func TestEnableLoginProfilesOutsideHostMutexAndNoPartialState(t *testing.T) {
	t.Run("blocking_login_profiles_does_not_stall_status_or_service", func(t *testing.T) {
		f := newHostFixture(t)
		entered := make(chan struct{})
		release := make(chan struct{})
		f.o.LoginProfiles = func(context.Context) (app.LoginProfiles, error) {
			close(entered)
			<-release
			return &stubLoginProfiles{}, nil
		}
		f.start(t)

		enableErr := make(chan error, 1)
		go func() { enableErr <- f.h.Enable(t.Context()) }()

		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("LoginProfiles was not called by Enable")
		}

		// All of these acquire h.mu; none may block while LoginProfiles is in-flight.
		probeDone := make(chan error, 1)
		go func() {
			state, err := f.h.Status(t.Context())
			if err != nil || state.Enabled {
				probeDone <- errors.New("unexpected Status during Enable")
				return
			}
			if _, err := f.h.Service(); pa.Code(err) != pa.Disabled {
				probeDone <- errors.New("unexpected Service during Enable")
				return
			}
			if _, err := f.h.AgentRests(t.Context()); err != nil {
				probeDone <- err
				return
			}
			_ = f.h.WorkReviewSettled(t.Context(), pa.WorkLink{TaskID: "t"}, false)
			_, _ = f.h.ComputerBotPolicy("bot-1")
			probeDone <- nil
		}()

		select {
		case err := <-probeDone:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatal("Status/Service/store accessors deadlocked while LoginProfiles blocked")
		}

		close(release)
		if err := <-enableErr; err != nil {
			t.Fatalf("Enable failed after releasing LoginProfiles: %v", err)
		}
		state, err := f.h.Status(t.Context())
		if err != nil || !state.Enabled {
			t.Fatalf("Status after Enable = (%+v, %v), want Enabled=true", state, err)
		}
	})

	t.Run("login_profiles_error_leaves_no_partial_state", func(t *testing.T) {
		f := newHostFixture(t)
		wantErr := errors.New("login profile boom")
		var fail atomic.Bool
		fail.Store(true)
		f.o.LoginProfiles = func(context.Context) (app.LoginProfiles, error) {
			if fail.Load() {
				return nil, wantErr
			}
			return &stubLoginProfiles{}, nil
		}
		f.start(t)
		if err := f.h.Enable(t.Context()); !errors.Is(err, wantErr) {
			t.Fatalf("Enable error = %v, want %v", err, wantErr)
		}
		f.h.mu.Lock()
		partial := f.h.store != nil || f.h.groups != nil || f.h.rooms != nil || f.h.team != nil || f.h.profiles != nil || f.h.service != nil || f.h.enabled
		f.h.mu.Unlock()
		if partial {
			t.Fatal("failed LoginProfiles left partial state on Host")
		}
		fail.Store(false)
		if err := f.h.Enable(t.Context()); err != nil {
			t.Fatalf("retry Enable after LoginProfiles recovery failed: %v", err)
		}
	})
}

func TestDisableAndCloseWaitForInFlightStartupRecovery(t *testing.T) {
	for _, closeHost := range []bool{false, true} {
		name := "disable"
		if closeHost {
			name = "close"
		}
		t.Run(name, func(t *testing.T) {
			n := startNative(t, nil)
			f, ctx := n.f, t.Context()
			_ = fixtureReceive(t, f.p.sessions)
			// Close while a turn is running so the restarted Host has startup recovery work.
			if err := f.h.Close(ctx); err != nil {
				t.Fatal(err)
			}

			recoveryEntered := make(chan struct{})
			releaseRecovery := make(chan struct{})
			var enteredOnce sync.Once
			var blockSource atomic.Bool
			var recoveryExited atomic.Bool

			baseSource := f.o.Source
			f.o.Source = func(sctx context.Context, key pa.BotKey, write bool) (pa.SourceStatus, error) {
				if blockSource.Load() && write {
					enteredOnce.Do(func() { close(recoveryEntered) })
					<-releaseRecovery
					recoveryExited.Store(true)
				}
				return baseSource(sctx, key, write)
			}
			f.setBroker(f.broker(t, f.rawBroker.Ledger.Dir))
			f.o.NativeWork = nil
			f.o.DeferBackgroundStart = true
			f.start(t)
			f.enable(t)

			blockSource.Store(true)
			f.h.StartBackgroundWork()

			select {
			case <-recoveryEntered:
			case <-time.After(3 * time.Second):
				t.Fatal("startup recovery goroutine did not enter")
			}

			stopDone := make(chan error, 1)
			go func() {
				if closeHost {
					stopDone <- f.h.Close(ctx)
				} else {
					stopDone <- f.h.Disable(ctx)
				}
			}()

			// Disable/Close must NOT return while the startup recovery goroutine is still active.
			select {
			case err := <-stopDone:
				close(releaseRecovery)
				t.Fatalf("%s returned early while startup recovery was still in flight: err=%v exited=%v", name, err, recoveryExited.Load())
			case <-time.After(60 * time.Millisecond):
			}

			close(releaseRecovery)
			select {
			case err := <-stopDone:
				if err != nil {
					t.Fatalf("%s failed after startup recovery exited: %v", name, err)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("%s did not return after startup recovery exited", name)
			}
			if !recoveryExited.Load() {
				t.Fatalf("%s returned before startup recovery finished", name)
			}
		})
	}
}

type hookSteeringStubSession struct {
	*fixtureSession
	hookSteering atomic.Bool
	mu           sync.Mutex
	puller       func(context.Context) ([]app.PromptRequest, error)
}

var _ app.HookSteeringSession = (*hookSteeringStubSession)(nil)

func (s *hookSteeringStubSession) UsesHookSteering() bool { return s.hookSteering.Load() }
func (s *hookSteeringStubSession) SetSteerPuller(fn func(context.Context) ([]app.PromptRequest, error)) {
	s.mu.Lock()
	s.puller = fn
	s.mu.Unlock()
}
func (s *hookSteeringStubSession) pull(ctx context.Context) ([]app.PromptRequest, error) {
	s.mu.Lock()
	fn := s.puller
	s.mu.Unlock()
	if fn == nil {
		return nil, nil
	}
	return fn(ctx)
}

type hookSteeringUnmeasuredSession struct {
	app.ProviderSession
	hs *hookSteeringStubSession
}

func (s *hookSteeringUnmeasuredSession) SupportsSteering(images bool) bool {
	return s.hs.SupportsSteering(images)
}
func (s *hookSteeringUnmeasuredSession) Steer(ctx context.Context, q app.PromptRequest) (app.SteerOutcome, error) {
	return s.hs.Steer(ctx, q)
}
func (s *hookSteeringUnmeasuredSession) UsesHookSteering() bool { return s.hs.UsesHookSteering() }
func (s *hookSteeringUnmeasuredSession) SetSteerPuller(fn func(context.Context) ([]app.PromptRequest, error)) {
	s.hs.SetSteerPuller(fn)
}

type hookSteeringStubProvider struct {
	measured bool
	last     *hookSteeringStubSession
}

func (p *hookSteeringStubProvider) Capabilities(context.Context, pa.Bot) (pa.Capabilities, error) {
	return pa.Capabilities{}, nil
}
func (p *hookSteeringStubProvider) Open(_ context.Context, q app.OpenRequest, sink func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
	base := &fixtureSession{p: &fixtureProvider{}, q: q, sink: sink, reply: make(chan app.PromptResult, 1)}
	stub := &hookSteeringStubSession{fixtureSession: base}
	stub.hookSteering.Store(true)
	p.last = stub
	if p.measured {
		return stub, nil
	}
	return &hookSteeringUnmeasuredSession{ProviderSession: base, hs: stub}, nil
}

func TestOwnedProviderForwardsHookSteeringSession(t *testing.T) {
	for _, measured := range []bool{false, true} {
		name := "ownedSession"
		if measured {
			name = "measuredSession"
		}
		t.Run(name, func(t *testing.T) {
			n := startNative(t, nil)
			f, ctx := n.f, t.Context()
			_ = fixtureReceive(t, f.p.sessions)
			x, err := f.h.store.Export(ctx, n.bot.Key)
			if err != nil {
				t.Fatal(err)
			}
			inner := &hookSteeringStubProvider{measured: measured}
			op := &ownedProvider{h: f.h, p: inner}
			q := app.OpenRequest{
				Bot:     x.Bot,
				Binding: x.Bindings[0],
			}
			sess, err := op.Open(ctx, q, func(context.Context, app.ProtocolEvent) error { return nil })
			if err != nil {
				t.Fatalf("ownedProvider.Open failed: %v", err)
			}
			hs, ok := sess.(app.HookSteeringSession)
			if !ok {
				t.Fatalf("ownedProvider.Open returned %T which does not implement app.HookSteeringSession", sess)
			}
			if !hs.UsesHookSteering() {
				t.Fatal("UsesHookSteering() = false while open, want true")
			}

			var pullCalls atomic.Int64
			hs.SetSteerPuller(func(context.Context) ([]app.PromptRequest, error) {
				pullCalls.Add(1)
				return []app.PromptRequest{{Text: "steered-note"}}, nil
			})
			got, err := inner.last.pull(ctx)
			if err != nil || len(got) != 1 || got[0].Text != "steered-note" || pullCalls.Load() != 1 {
				t.Fatalf("forwarded puller = (%+v, %v, calls=%d), want 1 steered-note", got, err, pullCalls.Load())
			}

			if err := sess.Close(ctx); err != nil {
				t.Fatal(err)
			}
			if hs.UsesHookSteering() {
				t.Fatal("UsesHookSteering() = true after Close, want false")
			}
			gotAfterClose, err := inner.last.pull(ctx)
			if err != nil || len(gotAfterClose) != 0 || pullCalls.Load() != 1 {
				t.Fatalf("puller invoked after Close: got=(%+v, %v, calls=%d), want (nil, nil, 1)", gotAfterClose, err, pullCalls.Load())
			}
		})
	}
}

func TestBindDiscoveryToolFailsClosedOnLookupErrorAndMissingRecord(t *testing.T) {
	setupWorker := func(t *testing.T) (*hostFixture, pa.BotKey, app.OpenRequest) {
		t.Helper()
		f := newHostFixture(t)
		f.o.Discovery = &board.DiscoveryService{}
		f.o.DeferBackgroundStart = true
		f.start(t)
		f.enable(t)
		owner := f.create(t, "Owner")
		if _, err := f.send(t, owner, "owner-send"); err != nil {
			t.Fatal(err)
		}
		main := fixtureReceive(t, f.p.sessions)
		_ = fixtureReceive(t, f.p.sent)

		bgTools := main.q.Tools.(app.BackgroundTools)
		if _, err := bgTools.AddBackgroundWork(t.Context(), "bg-task-1", "Ordinary background task", "Run an ordinary task."); err != nil {
			t.Fatal(err)
		}
		// End the coordinating turn so StartBackgroundTask can launch the worker.
		main.reply <- app.PromptResult{FinalText: "Delegated."}
		fixtureEventually(t, func() bool {
			x, err := f.h.store.Export(t.Context(), owner.Key)
			return err == nil && x.Conversation.ActiveTurnID == ""
		})
		f.h.tickBackgroundTasks(t.Context())
		worker := fixtureReceive(t, f.p.sessions)
		_ = fixtureReceive(t, f.p.sent)
		return f, worker.q.Bot.Key, worker.q
	}

	t.Run("ordinary_background_task_succeeds_with_normal_tools", func(t *testing.T) {
		f, _, q := setupWorker(t)
		life, tools, err := f.h.tools(t.Context(), q)
		if err != nil {
			t.Fatalf("tools() failed for ordinary background task: %v", err)
		}
		defer life.invalidate()
		if tools.discoveryWorker {
			t.Fatal("ordinary background task unexpectedly bound as discoveryWorker")
		}
		if !tools.caps.dispatch || !tools.caps.workRead {
			t.Fatalf("ordinary background task missing expected caps: %+v", tools.caps)
		}
	})

	t.Run("missing_task_record_fails_closed", func(t *testing.T) {
		f, _, q := setupWorker(t)
		if _, err := f.o.Database.ExecContext(t.Context(),
			`DELETE FROM project_assistant_background_tasks WHERE task=?`, q.Binding.Fence.ConversationID); err != nil {
			t.Fatal(err)
		}
		life, _, err := f.h.tools(t.Context(), q)
		if err == nil {
			life.invalidate()
			t.Fatal("tools() unexpectedly succeeded with missing background task record; must fail closed")
		}
		var typed *pa.Failure
		if !errors.As(err, &typed) || typed.Code != pa.NotFound || typed.Field != "background_task" {
			t.Fatalf("missing task record error = %v, want pa_not_found/background_task", err)
		}
	})

	t.Run("mismatched_task_record_fails_closed", func(t *testing.T) {
		f, _, q := setupWorker(t)
		if _, err := f.o.Database.ExecContext(t.Context(),
			`UPDATE project_assistant_background_tasks SET task='other-task-id' WHERE task=?`, q.Binding.Fence.ConversationID); err != nil {
			t.Fatal(err)
		}
		life, _, err := f.h.tools(t.Context(), q)
		if err == nil {
			life.invalidate()
			t.Fatal("tools() unexpectedly succeeded when DiscoveryTask missed the task record; must fail closed")
		}
		var typed *pa.Failure
		if !errors.As(err, &typed) || typed.Code != pa.NotFound || typed.Field != "background_task" {
			t.Fatalf("mismatched task record error = %v, want pa_not_found/background_task", err)
		}
	})

	t.Run("corrupt_task_json_fails_closed", func(t *testing.T) {
		f, _, q := setupWorker(t)
		if _, err := f.o.Database.ExecContext(t.Context(),
			`UPDATE project_assistant_background_tasks SET data=? WHERE task=?`, []byte("{not-json"), q.Binding.Fence.ConversationID); err != nil {
			t.Fatal(err)
		}
		life, _, err := f.h.tools(t.Context(), q)
		if err == nil {
			life.invalidate()
			t.Fatal("tools() unexpectedly succeeded on corrupt background task JSON; must fail closed")
		}
	})

	t.Run("db_lookup_error_fails_closed", func(t *testing.T) {
		f, _, q := setupWorker(t)
		// Drop the table so the DiscoveryTask SQL query errors out after openToolScope succeeds.
		if _, err := f.o.Database.ExecContext(t.Context(), `DROP TABLE project_assistant_background_tasks`); err != nil {
			t.Fatal(err)
		}
		life, _, err := f.h.tools(t.Context(), q)
		if err == nil {
			life.invalidate()
			t.Fatal("tools() unexpectedly succeeded on SQL lookup error; must fail closed")
		}
	})
}
