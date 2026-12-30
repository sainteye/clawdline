package projectassistanthost

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestRoutineTickStopRetainsItsOwnerUntilObserved(t *testing.T) {
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	// Replace only this fixture's tick with a controlled outstanding owner.
	f.h.routineStop()
	<-f.h.routineDone
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan struct{})
	defer close(done)
	f.h.routineStop = stop
	f.h.routineDone = done
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if e := f.h.Disable(cancelled); pa.Code(e) != pa.ExecutionEffectUnknown {
		t.Fatal(e)
	}
	if ctx.Err() == nil {
		t.Fatal("stop did not cancel its tick")
	}
	if e := f.h.Enable(context.Background()); pa.Code(e) != pa.ExecutionEffectUnknown {
		t.Fatalf("reenable replaced an outstanding tick: %v", e)
	}
	if f.factories.Load() != 0 {
		t.Fatal("tick cleanup constructed a provider")
	}
}

func TestRoutineCompletionRetryKeepsOneResultWithoutAnotherPrompt(t *testing.T) {
	f := newHostFixture(t)
	f.o.Limits.CleanupTimeout = 2 * time.Second
	f.start(t)
	f.enable(t)
	b := f.create(t, "bot")
	if _, e := f.send(t, b, "main"); e != nil {
		t.Fatal(e)
	}
	main := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	tools, ok := main.q.Tools.(app.RoutineTools)
	if !ok {
		t.Fatal("missing bound routine tools")
	}
	paused := false
	saved, e := tools.Routines(context.Background(), app.RoutineRequest{Action: "save", IdempotencyKey: "save", Name: "Fixture", Instruction: "Return one result", IntervalSeconds: 3600, Enabled: &paused})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = tools.Routines(context.Background(), app.RoutineRequest{Action: "test", IdempotencyKey: "test", ID: saved.ID}); e != nil {
		t.Fatal(e)
	}
	// A reused key cannot turn an accepted test run into a deletion.
	_, e = tools.Routines(context.Background(), app.RoutineRequest{Action: "delete", IdempotencyKey: "test", ID: saved.ID})
	if pa.Code(e) != pa.IdempotencyConflict {
		t.Fatalf("action was absent from the durable command identity: %v", e)
	}
	main.reply <- app.PromptResult{}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
	if e = f.h.engine.Routines.TickRoutines(context.Background(), b.Key); e != nil {
		t.Fatal(e)
	}
	routine := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	if !strings.HasPrefix(routine.q.Bot.Key.BotID, "thread-routine-") || routine.q.Binding.SessionSlot != "" || routine.q.Resume {
		t.Fatalf("routine did not run on isolated worker thread: open=%+v", routine.q)
	}
	workerKey := routine.q.Bot.Key
	x, e := f.h.store.Export(context.Background(), b.Key)
	if e != nil || len(x.RoutineRuns) != 1 {
		t.Fatal(x.RoutineRuns, e)
	}
	run := x.RoutineRuns[0]
	sql := fmt.Sprintf(`CREATE TRIGGER fail_routine_terminal BEFORE INSERT ON project_assistant_receipts WHEN NEW.command_key='runtime-finish-%s' BEGIN SELECT RAISE(ABORT,'fixture terminal failure'); END`, run.TurnID)
	if _, e = f.o.Database.Exec(sql); e != nil {
		t.Fatal(e)
	}
	routine.reply <- app.PromptResult{FinalText: "One durable routine result."}
	// Usage can be unknown while a normal read holds the actor lock. The
	// public recovery refusal proves that the failed terminal commit actually
	// retained its owner before the fixture removes the injected SQL failure.
	fixtureEventually(t, func() bool { return pa.Code(f.h.Recover(context.Background(), workerKey)) == pa.ExecutionEffectUnknown })
	if f.p.opens.Load() != 2 {
		t.Fatal("failed terminal save replayed a prompt")
	}
	if _, e = f.o.Database.Exec(`DROP TRIGGER fail_routine_terminal`); e != nil {
		t.Fatal(e)
	}
	if e = f.h.Disable(context.Background()); e != nil {
		t.Fatalf("verified completion could not be retried: %v", e)
	}
	x, e = f.h.store.Export(context.Background(), b.Key)
	if e != nil {
		t.Fatal(e)
	}
	count := 0
	for _, m := range x.Messages {
		if m.Text == "One durable routine result." {
			count++
		}
	}
	wx, e := f.h.store.Export(context.Background(), workerKey)
	if e != nil {
		t.Fatal(e)
	}
	workerCount := 0
	for _, m := range wx.Messages {
		if m.Text == "One durable routine result." && m.TurnID == run.TurnID {
			workerCount++
		}
	}
	if count != 1 || workerCount != 1 || len(x.RoutineRuns) != 1 || x.RoutineRuns[0].State != pa.TurnSucceeded {
		t.Fatal("terminal retry lost or duplicated outcome", count, workerCount, x.RoutineRuns)
	}
	f.enable(t)
	if f.p.opens.Load() != 2 {
		t.Fatal("reenable replayed the completed routine")
	}
}

type routineNoResumeProvider struct{ app.Provider }

func (p routineNoResumeProvider) Capabilities(ctx context.Context, b pa.Bot) (pa.Capabilities, error) {
	c, e := p.Provider.Capabilities(ctx, b)
	c.Resume = false
	return c, e
}

func TestRoutineUnsupportedResumeRefusesSavingWithoutBreakingChat(t *testing.T) {
	f := newHostFixture(t)
	original := f.o.Provider
	f.o.Provider = func() (app.Provider, error) { p, e := original(); return routineNoResumeProvider{p}, e }
	f.start(t)
	f.enable(t)
	b := f.create(t, "bot")
	if _, e := f.send(t, b, "main"); e != nil {
		t.Fatal(e)
	}
	main := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	tools := main.q.Tools.(app.RoutineTools)
	_, e := tools.Routines(context.Background(), app.RoutineRequest{Action: "save", IdempotencyKey: "unsupported-save", Name: "Fixture", Instruction: "No replacement", IntervalSeconds: 3600})
	if pa.Code(e) != pa.ResumeUnsupported {
		t.Fatal(e)
	}
	x, e := f.h.store.Export(context.Background(), b.Key)
	if e != nil || len(x.Routines) != 0 || len(x.RoutineRuns) != 0 {
		t.Fatal("unsupported schedule was stored", x.Routines, e)
	}
	main.reply <- app.PromptResult{FinalText: "Ordinary chat remains available."}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
	if f.p.opens.Load() != 1 {
		t.Fatal("unsupported schedule opened another session")
	}
}

func TestRoutineOnceAdmissionRollsBackAndDoesNotReplay(t *testing.T) {
	f := newHostFixture(t)
	base := time.Now()
	var millis atomic.Int64
	millis.Store(base.UnixMilli())
	f.o.Clock = func() time.Time { return time.UnixMilli(millis.Load()) }
	f.start(t)
	f.enable(t)
	// Keep admission controlled while still exercising the real Host/store/actor.
	f.h.routineStop()
	<-f.h.routineDone
	b := f.create(t, "once")
	if _, err := f.send(t, b, "main"); err != nil {
		t.Fatal(err)
	}
	main := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	tools := main.q.Tools.(app.RoutineTools)
	request := app.RoutineRequest{Action: "save", IdempotencyKey: "once-save", Name: "Once", Instruction: "Return one result", TimeoutSeconds: 7200, Triggers: []pa.RoutineTrigger{{Type: "once", At: base.Add(time.Minute).UnixMilli()}}}
	saved, err := tools.Routines(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	x, err := f.h.store.Export(context.Background(), b.Key)
	if err != nil {
		t.Fatal(err)
	}
	due := x.Routines[0].NextDue
	// Repeated enable must not reset an already enabled schedule.
	on := true
	if _, err = tools.Routines(context.Background(), app.RoutineRequest{Action: "enable", IdempotencyKey: "still-enabled", ID: saved.ID, Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.o.Database.Exec(`CREATE TRIGGER fail_once_admission BEFORE INSERT ON project_assistant_receipts WHEN NEW.command_key LIKE 'routine-due-%' BEGIN SELECT RAISE(ABORT,'fixture once failure'); END`); err != nil {
		t.Fatal(err)
	}
	millis.Store(base.Add(time.Minute).UnixMilli())
	if err = f.h.engine.Routines.TickRoutines(context.Background(), b.Key); err == nil {
		t.Fatal("injected admission failure accepted")
	}
	x, err = f.h.store.Export(context.Background(), b.Key)
	if err != nil || len(x.RoutineRuns) != 0 || !x.Routines[0].NextDue.Equal(due) {
		t.Fatal("failed admission consumed once", x.Routines, x.RoutineRuns, err)
	}
	if _, err = f.o.Database.Exec(`DROP TRIGGER fail_once_admission`); err != nil {
		t.Fatal(err)
	}
	if err = f.h.engine.Routines.TickRoutines(context.Background(), b.Key); err != nil {
		t.Fatal(err)
	}
	if err = f.h.engine.Routines.TickRoutines(context.Background(), b.Key); err != nil {
		t.Fatal(err)
	}
	// Editing a now-spent once trigger must preserve it and its saved timeout.
	request.ID, request.IdempotencyKey, request.Name, request.TimeoutSeconds = saved.ID, "once-edit", "Renamed once", 0
	if _, err = tools.Routines(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	x, err = f.h.store.Export(context.Background(), b.Key)
	if err != nil || len(x.RoutineRuns) != 1 || !x.Routines[0].NextDue.IsZero() || x.Routines[0].TimeoutSeconds != 7200 {
		t.Fatal("edit rearmed or changed timeout", x.Routines, x.RoutineRuns, err)
	}
	main.reply <- app.PromptResult{}
	routine := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	if !strings.HasPrefix(prompt.Text, "Clawdline triggered this routine. Skip the opening acknowledgement.\n\n"+request.Instruction) {
		t.Fatalf("routine could be mistaken for a direct user task: %q", prompt.Text)
	}
	if routine.q.Resume || !strings.HasPrefix(routine.q.Bot.Key.BotID, "thread-routine-") || routine.q.Binding.SessionSlot != "" {
		t.Fatalf("once did not run on isolated worker thread: open=%+v", routine.q)
	}
	routine.reply <- app.PromptResult{FinalText: "Once completed."}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
	if err = f.h.engine.Routines.TickRoutines(context.Background(), b.Key); err != nil {
		t.Fatal(err)
	}
	x, err = f.h.store.Export(context.Background(), b.Key)
	if err != nil || len(x.RoutineRuns) != 1 || x.RoutineRuns[0].State != pa.TurnSucceeded || f.p.opens.Load() != 2 {
		t.Fatal("once replayed or never completed", x.RoutineRuns, err)
	}
}

func TestRoutineProgressRejectsWritesFromBeforeForget(t *testing.T) {
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	b := f.create(t, "progress")
	if _, err := f.send(t, b, "main"); err != nil {
		t.Fatal(err)
	}
	main := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	tools := main.q.Tools.(app.RoutineTools)
	paused := false
	saved, err := tools.Routines(context.Background(), app.RoutineRequest{Action: "save", IdempotencyKey: "definition", Name: "Fixture", Instruction: "Return a result", IntervalSeconds: 3600, Enabled: &paused})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tools.Routines(context.Background(), app.RoutineRequest{Action: "save_progress", IdempotencyKey: "progress", ID: saved.ID, Content: "Handled up to #40"}); err != nil {
		t.Fatal(err)
	}
	service, _ := f.h.Service()
	if _, err = service.Forget(context.Background(), app.ForgetRequest{Command: pa.Command{Key: b.Key, Operation: pa.ForgetOperation, IdempotencyKey: "forget-progress"}, Project: b.Project, ExpectedRevision: 1, SourceIDs: []string{"earlier-source"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = tools.Routines(context.Background(), app.RoutineRequest{Action: "save_progress", IdempotencyKey: "after-forget", ID: saved.ID, Content: "Handled up to #60"}); pa.Code(err) != pa.ContextStale {
		t.Fatal("old execution restored a note", err)
	}
	read, err := tools.Routines(context.Background(), app.RoutineRequest{Action: "read_progress", ID: saved.ID})
	if err != nil || read.Progress == nil || *read.Progress != "" {
		t.Fatal("forget left progress visible", read, err)
	}
	main.reply <- app.PromptResult{}
	fixtureEventually(t, func() bool {
		x, err := f.h.store.Export(context.Background(), b.Key)
		return err == nil && len(x.Turns) == 1 && x.Turns[0].State == pa.TurnSucceeded
	})
	if _, err = tools.Routines(context.Background(), app.RoutineRequest{Action: "read_progress", ID: saved.ID}); err == nil {
		t.Fatal("closed native capability still read progress")
	}
}

func TestPeerRequestCreatesRoutineOnTheRecipientBot(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	f.o.Limits.MaxBots = 1
	now := time.Date(2026, time.November, 28, 9, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(now.Unix())
	f.o.Clock = func() time.Time { return time.Unix(clock.Load(), 0) }
	f.start(t)
	f.enable(t)
	sender, recipient := f.create(t, "sender"), f.create(t, "recipient")
	useBackgroundPeerWorker(t, f, recipient.Key)
	if _, err := f.send(t, sender, "schedule"); err != nil {
		t.Fatal(err)
	}
	main := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	q := pa.BotMessageRequest{
		IdempotencyKey: "schedule", TargetBotID: recipient.Key.BotID, CreateRoutine: true,
		Text: "Create the daily check at 18:30 in Asia/Taipei.",
	}
	x, err := main.q.Tools.(app.CollaborationTools).MessageBot(ctx, q)
	if err != nil || x.RequestWorkerID == "" {
		t.Fatalf("request did not reach a private worker: %+v, %v", x, err)
	}
	main.reply <- app.PromptResult{}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, sender.Key, x.SourceTurnID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	f.h.tickBackgroundTasks(ctx)
	worker := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	if prompt.Turn.Origin != pa.BotRequestOrigin || worker.q.Bot.Key == recipient.Key ||
		!strings.Contains(prompt.Text, "Use save_routine without an id") {
		t.Fatalf("unexpected recipient prompt: %+v", prompt)
	}
	visibility := worker.q.Tools.(app.ToolVisibility)
	if !visibility.ToolVisible("save_routine") {
		t.Fatal("save_routine is missing from the recipient's peer-request tools")
	}
	tools := worker.q.Tools.(app.RoutineTools)
	for _, req := range []app.RoutineRequest{
		{Action: "list"}, {Action: "delete", ID: "any"},
		{Action: "save", ID: "existing"},
		{Action: "save", Triggers: []pa.RoutineTrigger{{Type: "webhook"}}},
	} {
		if _, err = tools.Routines(ctx, req); pa.Code(err) != pa.ScopeDenied {
			t.Fatalf("delegated action escaped its scope: %+v, %v", req, err)
		}
	}
	request := app.RoutineRequest{
		Action: "save", IdempotencyKey: "daily", Name: "Daily check", Instruction: "Return one result",
		Triggers: []pa.RoutineTrigger{{Type: "cron", Expression: "30 18 * * *", TimeZone: "Asia/Taipei"}},
	}
	first, err := tools.Routines(ctx, request)
	if err != nil || first.ID == "" {
		t.Fatalf("save_routine: %+v, %v", first, err)
	}
	replay, err := tools.Routines(ctx, request)
	if err != nil || replay.ID != first.ID {
		t.Fatalf("retry did not return the same routine: %+v, %v", replay, err)
	}
	request.IdempotencyKey = "another"
	if _, err = tools.Routines(ctx, request); pa.Code(err) != pa.IdempotencyConflict {
		t.Fatalf("one request created a second routine: %v", err)
	}
	defs, runs, err := f.h.store.Routines(ctx, recipient.Key)
	due := time.Date(2026, time.November, 28, 10, 30, 0, 0, time.UTC)
	if err != nil || len(defs) != 1 || len(runs) != 0 || defs[0].ID != first.ID ||
		defs[0].ConversationID != recipient.ConversationID || !defs[0].Enabled || !defs[0].NextDue.Equal(due) {
		t.Fatalf("recipient's schedule: %+v, runs=%+v, err=%v", defs, runs, err)
	}
	for _, key := range []pa.BotKey{sender.Key, worker.q.Bot.Key} {
		defs, _, err = f.h.store.Routines(ctx, key)
		if err != nil || len(defs) != 0 {
			t.Fatalf("routine leaked to %v: %+v, %v", key, defs, err)
		}
	}
	worker.reply <- app.PromptResult{FinalText: "Saved " + first.ID}
	reply := fixtureReceive(t, f.p.sessions)
	replyPrompt := fixtureReceive(t, f.p.sent)
	if replyPrompt.Turn.Origin != pa.BotReplyOrigin || reply.q.Bot.Key != sender.Key {
		t.Fatalf("expected the sender's correlated reply, got %+v", replyPrompt.Turn)
	}
	q.IdempotencyKey = "automatic"
	if _, err = reply.q.Tools.(app.CollaborationTools).MessageBot(ctx, q); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("a reply delegated a schedule without a fresh user turn: %v", err)
	}
	reply.reply <- app.PromptResult{}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, sender.Key, replyPrompt.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	clock.Store(due.Unix())
	fixtureEventually(t, func() bool {
		err := f.h.engine.Routines.TickRoutines(ctx, recipient.Key)
		if err != nil && pa.Code(err) != pa.CapacityFull {
			t.Fatal(err)
		}
		return err == nil
	})
	run := fixtureReceive(t, f.p.sessions)
	runPrompt := fixtureReceive(t, f.p.sent)
	if !strings.HasPrefix(run.q.Bot.Key.BotID, "thread-routine-") || run.q.Binding.SessionSlot != "" ||
		runPrompt.Turn.RoutineRunID == "" || !strings.Contains(runPrompt.Text, request.Instruction) {
		t.Fatalf("scheduler did not launch the recipient's routine: %+v", runPrompt)
	}
	run.reply <- app.PromptResult{FinalText: "One scheduled result."}
	fixtureEventually(t, func() bool {
		_, runs, err := f.h.store.Routines(ctx, recipient.Key)
		return err == nil && len(runs) == 1 && runs[0].Published && runs[0].State == pa.TurnSucceeded
	})
	if _, err = f.send(t, recipient, "first-chat"); err != nil {
		t.Fatal(err)
	}
	chat := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	if chat.q.Bot.Key != recipient.Key || chat.q.Resume || chat.q.Binding.SessionSlot != "" {
		t.Fatalf("the first chat inherited the routine session: %+v", chat.q.Binding)
	}
	chat.reply <- app.PromptResult{}
}

func TestRoutineTickNeedTracksFutureWakeAndMainQueuedRuns(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	later := now.Add(5 * time.Minute)
	sooner := now.Add(2 * time.Minute)

	// Future schedule and future NotBefore do not need a tick yet, and record earliest wake.
	needed, hasMain, wake := routineTickNeed(
		[]pa.Routine{
			{ID: "r1", Enabled: true, NextDue: later},
			{ID: "r2", Enabled: false, NextDue: now.Add(-time.Minute)},
			{ID: "r3", Enabled: true, Deleted: true, NextDue: now.Add(-time.Minute)},
		},
		[]pa.RoutineRun{
			{ID: "run-future", State: pa.TurnQueued, NotBefore: sooner},
		},
		now,
	)
	if needed || hasMain || !wake.Equal(sooner) {
		t.Fatalf("future only: needed=%v hasMain=%v wake=%v (want false, false, %v)", needed, hasMain, wake, sooner)
	}

	// Unadmitted due queued run needs a tick and is eligible for idle-mark deduplication.
	needed, hasMain, wake = routineTickNeed(
		[]pa.Routine{{ID: "r1", Enabled: true, NextDue: later}},
		[]pa.RoutineRun{{ID: "run-blocked", State: pa.TurnQueued}},
		now,
	)
	if !needed || hasMain || !wake.Equal(later) {
		t.Fatalf("unadmitted queued: needed=%v hasMain=%v wake=%v (want true, false, %v)", needed, hasMain, wake, later)
	}

	// Main-chat queued turn marks hasMainQueued so routineTick never suppresses kicking it.
	needed, hasMain, _ = routineTickNeed(
		nil,
		[]pa.RoutineRun{{ID: "run-main", State: pa.TurnQueued, TurnID: "turn-1"}},
		now,
	)
	if !needed || !hasMain {
		t.Fatalf("main queued: needed=%v hasMain=%v (want true, true)", needed, hasMain)
	}
}

func TestRoutineSweepReusableObeysFrontierAndWakeTime(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	wake := now.Add(30 * time.Second)
	cached := routineSweepCache{valid: true, frontier: 42, nextWake: wake}

	if !routineSweepReusable(cached, 42, true, now) {
		t.Fatal("matching frontier before nextWake should reuse sweep")
	}
	if !routineSweepReusable(routineSweepCache{valid: true, frontier: 42}, 42, true, now.Add(time.Hour)) {
		t.Fatal("matching frontier with no scheduled wake should reuse sweep")
	}
	if routineSweepReusable(cached, 42, true, wake) {
		t.Fatal("sweep must not be reused once nextWake is reached")
	}
	if routineSweepReusable(cached, 43, true, now) {
		t.Fatal("sweep must not be reused after frontier advances")
	}
	if routineSweepReusable(cached, 42, false, now) {
		t.Fatal("sweep must not be reused when frontier read failed")
	}
	if routineSweepReusable(routineSweepCache{valid: false, frontier: 42, nextWake: wake}, 42, true, now) {
		t.Fatal("invalid cache must not be reused")
	}
}

func TestRoutineTickSweepCacheHitsInvalidatesAndWakes(t *testing.T) {
	f := newHostFixture(t)
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	setNow := func(next time.Time) {
		clockMu.Lock()
		now = next
		clockMu.Unlock()
	}
	f.o.Clock = getNow
	f.start(t)
	f.enable(t)
	// Stop the background ticker so stepRoutineSweep is driven deterministically.
	f.h.routineStop()
	<-f.h.routineDone

	b := f.create(t, "sweep-bot")
	runner := routineSweepRunner{
		db:              f.h.statusReader(),
		store:           f.h.store,
		machineID:       f.h.o.MachineID,
		runtime:         f.h.runtime,
		refreshCommands: f.h.refreshCommands,
		idleMarks:       map[pa.BotKey]routineIdleMark{},
	}

	// First sweep populates the cache; a repeat at the same frontier skips DB scans.
	if !runner.step(context.Background(), getNow(), false) {
		t.Fatal("first sweep did not run")
	}
	if !runner.sweep.valid || !runner.sweep.nextWake.IsZero() {
		t.Fatalf("expected valid cache with no wake, got %+v", runner.sweep)
	}
	if runner.step(context.Background(), getNow().Add(5*time.Second), false) {
		t.Fatal("unchanged frontier with no scheduled wake should hit cache")
	}

	// Saving an enabled scheduled routine advances RosterFrontier and invalidates the cache.
	if _, err := f.send(t, b, "setup"); err != nil {
		t.Fatal(err)
	}
	main := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	tools, ok := main.q.Tools.(app.RoutineTools)
	if !ok {
		t.Fatal("missing bound routine tools")
	}
	enabled := true
	if _, err := tools.Routines(context.Background(), app.RoutineRequest{
		Action:          "save",
		IdempotencyKey:  "save-sched-1",
		Name:            "Hourly check",
		Instruction:     "Run check",
		IntervalSeconds: 300,
		Enabled:         &enabled,
	}); err != nil {
		t.Fatalf("save routine: %v", err)
	}
	main.reply <- app.PromptResult{}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	defs, _, err := f.h.store.Routines(context.Background(), b.Key)
	if err != nil || len(defs) != 1 || defs[0].NextDue.IsZero() {
		t.Fatalf("stored routines = (%+v, %v), want 1 scheduled routine", defs, err)
	}
	due := defs[0].NextDue

	if !runner.step(context.Background(), getNow(), false) {
		t.Fatal("frontier advance after saving routine must invalidate sweep cache")
	}
	if !runner.sweep.valid || !runner.sweep.nextWake.Equal(due) {
		t.Fatalf("cached nextWake = %v, want %v", runner.sweep.nextWake, due)
	}
	if runner.step(context.Background(), due.Add(-time.Second), false) {
		t.Fatal("tick before NextDue should hit cache")
	}

	// Advancing the clock to NextDue wakes the sweep and fires the routine.
	setNow(due)
	if !runner.step(context.Background(), getNow(), false) {
		t.Fatal("tick at NextDue must bypass cache and run sweep")
	}
	routine := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	routine.reply <- app.PromptResult{}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
}
