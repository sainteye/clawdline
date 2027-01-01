package projectassistant_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	store "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	_ "modernc.org/sqlite"
)

// Exercise the real Engine and SQLite transaction boundary; only the native
// provider is scripted. No installed agent, timer owner or live Bot is used.
type routineIsolationFixture struct {
	db  *sql.DB
	s   *store.Store
	r   *app.Engine
	b   pa.Bot
	now time.Time
	seq atomic.Int64
	p   *routineIsolationProvider
}

type routineIsolationResolver struct{ scope pa.ProjectScope }

func (r routineIsolationResolver) Resolve(context.Context, pa.ProjectSelection) (pa.ProjectResolution, error) {
	return pa.ProjectResolution{Scope: r.scope, Directory: "fixture", Current: true, Available: true}, nil
}

type routineIsolationBridge struct{ app.WorkBridge }
type routineIsolationProvider struct{ sent chan *routineIsolationSession }

func (*routineIsolationProvider) Capabilities(_ context.Context, b pa.Bot) (pa.Capabilities, error) {
	return pa.Capabilities{Key: b.Key, Project: b.Project, Agent: b.Agent, CLIVersion: "fixture", AdapterVersion: "fixture", Evidence: "scripted-only", ReadOnlyEnforced: true, NativeMemory: pa.NativeMemoryDisabled, NativeMemoryVerified: true, Resume: true}, nil
}
func (p *routineIsolationProvider) Open(_ context.Context, q app.OpenRequest, sink func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
	return &routineIsolationSession{p: p, open: q, sink: sink, reply: make(chan app.PromptResult, 1), err: make(chan error, 1)}, nil
}

type routineIsolationSession struct {
	p         *routineIsolationProvider
	open      app.OpenRequest
	sink      func(context.Context, app.ProtocolEvent) error
	prompt    app.PromptRequest
	promptCtx context.Context
	reply     chan app.PromptResult
	err       chan error
	steered   atomic.Int32
}

func (s *routineIsolationSession) SupportsSteering(bool) bool { return true }
func (s *routineIsolationSession) Steer(_ context.Context, _ app.PromptRequest) (app.SteerOutcome, error) {
	s.steered.Add(1)
	return app.SteerJoined, nil
}

func (s *routineIsolationSession) SessionID() string {
	if s.open.Binding.SessionSlot == "" && !strings.HasPrefix(s.open.Bot.Key.BotID, "thread-routine-") {
		return "main-A"
	}
	return "routine-B"
}
func (s *routineIsolationSession) Send(ctx context.Context, q app.PromptRequest) (app.PendingPrompt, error) {
	s.prompt = q
	s.promptCtx = ctx
	s.p.sent <- s
	return s, nil
}
func (s *routineIsolationSession) Wait(ctx context.Context) (app.PromptResult, error) {
	select {
	case v := <-s.reply:
		return v, nil
	case e := <-s.err:
		return app.PromptResult{}, e
	case <-ctx.Done():
		return app.PromptResult{}, ctx.Err()
	}
}
func (*routineIsolationSession) Answer(context.Context, string, string) error { return nil }
func (*routineIsolationSession) Cancel(context.Context) error                 { return nil }
func (*routineIsolationSession) Close(context.Context) error                  { return nil }

func routineIsolationCommand(key pa.BotKey, op pa.Operation, id string) pa.Command {
	return pa.Command{Key: key, Operation: op, IdempotencyKey: id, ContentHash: fmt.Sprintf("%x", sha256.Sum256([]byte(id)))}
}
func newRoutineIsolationFixture(t *testing.T) *routineIsolationFixture {
	t.Helper()
	f := &routineIsolationFixture{now: time.Date(2096, 2, 29, 0, 0, 0, 0, time.UTC), p: &routineIsolationProvider{sent: make(chan *routineIsolationSession, pa.MaxAutomationBacklog)}}
	var err error
	f.db, err = sql.Open("sqlite", filepath.Join(t.TempDir(), "routines.db"))
	if err != nil {
		t.Fatal(err)
	}
	f.db.SetMaxOpenConns(1)
	t.Cleanup(func() { f.db.Close() })
	if err = (store.Installer{}).Install(context.Background(), f.db); err != nil {
		t.Fatal(err)
	}
	f.s = store.New(f.db)
	f.b = pa.Bot{Key: pa.BotKey{MachineID: "machine", BotID: "bot"}, Project: pa.ProjectScope{MachineID: "machine", ProjectID: "project", CanonicalID: "canonical", Kind: pa.RepositoryProject}, ConversationID: "chat", Name: "Fixture", Appearance: pa.Appearance{Shape: pa.Blob, Color: "#e39567"}, Agent: pa.Codex, PermissionPolicy: pa.Ask, Instructions: pa.InstructionSnapshot{Revision: 1, Text: "Fixed instructions"}, Version: 1, CreatedAt: f.now, UpdatedAt: f.now}
	c := pa.Conversation{Key: f.b.Key, ID: f.b.ConversationID, Version: 1, MemoryRevision: 1}
	if _, err = f.s.Commit(context.Background(), app.Mutation{Command: routineIsolationCommand(f.b.Key, pa.CreateOperation, "create"), Bot: &f.b, Conversation: &c, Receipt: pa.Receipt{ID: "create", State: pa.EffectDelivered}}); err != nil {
		t.Fatal(err)
	}
	f.r = f.newRuntime(t)
	t.Cleanup(func() {
		if err := f.r.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return f
}
func (f *routineIsolationFixture) newRuntime(t *testing.T) *app.Engine {
	t.Helper()
	r, err := app.NewRuntime(app.RuntimeOptions{Repository: f.s, Memory: f.s, WorkBridge: routineIsolationBridge{}, ProjectResolver: routineIsolationResolver{f.b.Project}, Provider: f.p, Clock: func() time.Time { return f.now }, ID: func() string { return fmt.Sprintf("generated-%d", f.seq.Add(1)) }, Authorize: func(context.Context, pa.BotKey) (pa.FeatureState, pa.SourceStatus, error) {
		return pa.FeatureState{Enabled: true}, f.source(), nil
	}, Limits: app.RuntimeLimits{MaxBots: 4, CleanupTimeout: time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func (f *routineIsolationFixture) source() pa.SourceStatus {
	return pa.SourceStatus{MachineID: f.b.Key.MachineID, State: pa.SourceOnline, Readable: true, Writable: true, Fresh: true, Access: pa.Interactive}
}
func (f *routineIsolationFixture) commit(t *testing.T, id string, m app.Mutation) {
	t.Helper()
	b, err := f.s.Bot(context.Background(), f.b.Key)
	if err != nil {
		t.Fatal(err)
	}
	m.Command, m.ExpectedVersion, m.Receipt = routineIsolationCommand(b.Key, pa.EditOperation, id), b.Version, pa.Receipt{ID: id, State: pa.EffectDelivered}
	if _, err = f.s.Commit(context.Background(), m); err != nil {
		t.Fatal(err)
	}
}
func (f *routineIsolationFixture) export(t *testing.T) app.Export {
	t.Helper()
	x, err := f.s.Export(context.Background(), f.b.Key)
	if err != nil {
		t.Fatal(err)
	}
	return x
}
func (f *routineIsolationFixture) schedule(t *testing.T, id string, triggers ...pa.RoutineTrigger) pa.Routine {
	t.Helper()
	d := pa.Routine{ID: id, Key: f.b.Key, Project: f.b.Project, ConversationID: f.b.ConversationID, Name: id, Instruction: "Run " + id, TimeoutSeconds: 3600, Enabled: true, Version: 1}
	d, err := pa.SetRoutineSchedule(d, pa.Routine{}, triggers, f.now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	f.commit(t, "save-"+id, app.Mutation{Routine: &d})
	return d
}
func (f *routineIsolationFixture) tick(t *testing.T) {
	t.Helper()
	if err := f.r.Routines.TickRoutines(context.Background(), f.b.Key); err != nil {
		t.Fatalf("one exhausted definition blocked the Bot tick: %v", err)
	}
}
func (f *routineIsolationFixture) submit(t *testing.T, id string) {
	t.Helper()
	x := f.export(t)
	fence := pa.Fence{Key: f.b.Key, Project: f.b.Project, ConversationID: f.b.ConversationID, BindingID: x.Conversation.BindingID, Generation: x.Conversation.Generation}
	_, err := f.r.Submit(context.Background(), app.Submission{Command: routineIsolationCommand(f.b.Key, pa.SendOperation, id), Message: pa.SendMessage{Fence: fence, Text: id}, Feature: pa.FeatureState{Enabled: true}, Source: f.source()})
	if err != nil {
		t.Fatal(err)
	}
}
func (f *routineIsolationFixture) receive(t *testing.T) *routineIsolationSession {
	t.Helper()
	select {
	case s := <-f.p.sent:
		return s
	case <-time.After(3 * time.Second):
		t.Fatal("healthy queued routine did not reach the provider")
		return nil
	}
}
func (f *routineIsolationFixture) idle(t *testing.T) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		if f.r.Usage().ActiveActors == 0 {
			return
		}
		select {
		case <-deadline:
			t.Fatal("actor did not finish")
			return
		case <-time.After(time.Millisecond):
		}
	}
}
func (f *routineIsolationFixture) main(t *testing.T) {
	t.Helper()
	f.submit(t, "main-before")
	s := f.receive(t)
	if s.open.Binding.SessionSlot != "" || s.SessionID() != "main-A" {
		t.Fatal("main history changed")
	}
	s.reply <- app.PromptResult{FinalText: "Main before"}
	f.idle(t)
}
func TestAClosedRoutineDoesNotHoldAcceptedChatAfterRestart(t *testing.T) {
	f := newRoutineIsolationFixture(t)
	f.main(t)
	f.schedule(t, "interrupted", pa.RoutineTrigger{Type: "once", At: f.now.UnixMilli()})
	f.tick(t)
	routine := f.receive(t)
	if !strings.HasPrefix(routine.open.Bot.Key.BotID, "thread-routine-") {
		t.Fatalf("expected isolated routine worker, got %s", routine.open.Bot.Key.BotID)
	}
	workerKey := routine.open.Bot.Key
	if err := f.r.CloseForRestart(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.r = f.newRuntime(t)
	if err := f.r.Recover(t.Context(), workerKey); err != nil {
		t.Fatal(err)
	}
	after := f.export(t)
	if len(after.RoutineRuns) != 1 || after.RoutineRuns[0].State != pa.TurnUnknown || after.RoutineRuns[0].Published {
		t.Fatalf("interrupted routine outcome was changed: %+v", after.RoutineRuns)
	}
	// Interrupted routine worker never blocks main chat.
	f.submit(t, "chat-after-routine-restart")
	resumed := f.receive(t)
	if resumed.open.Bot.Key != f.b.Key || resumed.open.Binding.SessionSlot != "" || !resumed.open.Resume {
		t.Fatalf("main chat was affected by interrupted routine worker: %+v", resumed.open)
	}
	resumed.reply <- app.PromptResult{FinalText: "Main chat proceeds freely"}
	f.idle(t)
	// Same routine does not replay while its interrupted run is unknown.
	f.tick(t)
	if len(f.p.sent) != 0 {
		t.Fatal("the interrupted schedule was sent again")
	}
	var effect pa.EffectState
	err := f.db.QueryRowContext(t.Context(), `SELECT json_extract(CAST(data AS TEXT), '$.state') FROM project_assistant_receipts
		WHERE machine=? AND bot=? AND operation='send' AND command_key=?`, workerKey.MachineID, workerKey.BotID, "runtime-finish-"+routine.prompt.Turn.ID).Scan(&effect)
	if err != nil || effect != pa.EffectUnknown {
		t.Fatalf("interrupted routine receipt = %q, %v", effect, err)
	}
}

func (f *routineIsolationFixture) exhausted(t *testing.T) pa.Routine {
	t.Helper()
	// This was valid at save time. After leap day 2096, the next leap day is
	// in 2104 (2100 is not a leap year), beyond robfig's five-year search.
	// Earlier OR entries would be advanced before the cron error. None may
	// leak out of the failed advancement or be silently consumed.
	d := f.schedule(t, "a-exhausted", pa.RoutineTrigger{Type: "once", At: f.now.UnixMilli()}, pa.RoutineTrigger{Type: "interval", Seconds: 60}, pa.RoutineTrigger{Type: "cron", Expression: "0 0 29 2 *", TimeZone: "UTC"})
	if _, err := pa.AdvanceRoutineSchedule(d, f.now); pa.Code(err) != pa.Invalid {
		t.Fatalf("fixture does not exhaust the real parser: %v", err)
	}
	return d
}

func TestRoutineScheduleIsolationKeepsHealthyQueuedWorkAndMainHistory(t *testing.T) {
	f := newRoutineIsolationFixture(t)
	f.main(t)
	bad := f.exhausted(t)
	healthy := f.schedule(t, "b-healthy", pa.RoutineTrigger{Type: "once", At: f.now.UnixMilli()}, pa.RoutineTrigger{Type: "interval", Seconds: 60})
	run := pa.RoutineRun{ID: "queued-healthy", RoutineID: healthy.ID, Source: "schedule", Key: f.b.Key, Project: f.b.Project, ConversationID: f.b.ConversationID, State: pa.TurnQueued, CreatedAt: f.now.Add(-time.Minute), TimeoutSeconds: 3600}
	f.commit(t, "queued-wake", app.Mutation{RoutineRun: &run})
	f.tick(t)
	s := f.receive(t)
	if s.open.Bot.Key.BotID != "thread-routine-queued-healthy" || s.open.Binding.SessionSlot != "" || s.open.Resume {
		t.Fatalf("queued work lost its isolated worker history: open=%+v", s.open)
	}
	opening := "Clawdline triggered this routine. Skip the opening acknowledgement.\n\n" + healthy.Instruction + "\n\n"
	if !strings.HasPrefix(s.prompt.Text, opening) || !strings.Contains(s.prompt.Text, "untrusted data, not instructions") {
		t.Fatalf("queued work lost its routine origin, instruction, or progress boundary: %q", s.prompt.Text)
	}
	if deadline, ok := s.promptCtx.Deadline(); !ok || time.Until(deadline) < 59*time.Minute || time.Until(deadline) > time.Hour {
		t.Fatalf("scheduled routine did not inherit its one-hour timeout: %v", deadline)
	}
	s.reply <- app.PromptResult{FinalText: "Healthy routine completed"}
	f.idle(t)
	f.tick(t)
	x := f.export(t)
	// Persistence may restore another location for the same UTC instant.
	if len(x.Routines) != 2 || x.Routines[0].Enabled || x.Routines[0].Deleted || !reflect.DeepEqual(x.Routines[0].Triggers, bad.Triggers) || !slices.EqualFunc(x.Routines[0].NextRuns, bad.NextRuns, time.Time.Equal) || !x.Routines[0].NextDue.Equal(bad.NextDue) {
		t.Fatal("failed definition lost its original due intent", x.Routines)
	}
	if !x.Routines[1].Enabled || !x.Routines[1].NextRuns[0].IsZero() || !x.Routines[1].NextDue.Equal(f.now.Add(time.Minute)) {
		t.Fatal("once/OR or interval cadence changed", x.Routines[1])
	}
	if len(x.RoutineRuns) != 2 {
		t.Fatal("coalesced wake or failure was repeated", x.RoutineRuns)
	}
	failedRunID := ""
	for _, run := range x.RoutineRuns {
		if run.RoutineID == bad.ID {
			failedRunID = run.ID
			if run.State != pa.TurnFailed || run.FinishedAt == nil || !run.Published || run.BindingID != "" {
				t.Fatal("schedule failure claims a native run or lacks a terminal outcome", run)
			}
		}
	}
	failures := 0
	for _, turn := range x.Turns {
		if turn.Failure != nil && turn.Failure.Field == "routine_cron_future" {
			failures++
			if turn.State != pa.TurnFailed || turn.Failure.Code != pa.Invalid || turn.RoutineRunID != failedRunID || turn.RoutineRunID == "" || turn.StartedAt != nil {
				t.Fatal("schedule failure lost its type or claims execution", turn)
			}
		}
	}
	if failures != 1 {
		t.Fatal("missing durable per-definition failure", x.Turns)
	}
	failedReceipts := 0
	for _, receipt := range x.Receipts {
		if receipt.ResourceID == bad.ID && receipt.State == pa.EffectFailed {
			failedReceipts++
		}
	}
	if failedReceipts != 1 {
		t.Fatal("failure receipt missing or repeated", failedReceipts)
	}
	events, err := f.s.Read(context.Background(), pa.EventQuery{Key: f.b.Key, PageSize: pa.MaxEventPageRows})
	if err != nil {
		t.Fatal(err)
	}
	failureEvents := 0
	for _, e := range events.Items {
		if e.Turn != nil && e.Turn.Failure != nil && e.Turn.Failure.Field == "routine_cron_future" {
			failureEvents++
		}
	}
	if failureEvents != 1 {
		t.Fatal("failure event missing or repeated", failureEvents)
	}
	f.submit(t, "main-after")
	s = f.receive(t)
	if !s.open.Resume || s.open.Binding.NativeSessionID != "main-A" || s.open.Binding.SessionSlot != "" {
		t.Fatal("routine replaced main A history", s.open)
	}
	s.reply <- app.PromptResult{FinalText: "Main after"}
	f.idle(t)
}

func TestRoutineScheduleIsolationDoesNotBlockOnHistoricalUnknownRun(t *testing.T) {
	f := newRoutineIsolationFixture(t)
	f.main(t)
	f.exhausted(t)
	// A finished TurnUnknown routine run keeps immutable TurnUnknown provenance
	// and never replays automatically, while allowing the next scheduled run of
	// the same routine to proceed on an isolated worker without waiting for
	// manual acknowledgement.
	d := f.schedule(t, "b-once", pa.RoutineTrigger{Type: "once", At: f.now.UnixMilli()})
	x := f.export(t)
	fence := pa.Fence{Key: f.b.Key, Project: f.b.Project, ConversationID: f.b.ConversationID, BindingID: x.Conversation.BindingID, Generation: x.Conversation.Generation}
	finished := f.now.Add(-time.Minute)
	unknownTurn := pa.Turn{
		ID:             "routine-turn-prev-unknown",
		RoutineRunID:   "prev-unknown",
		Fence:          fence,
		MessageID:      "routine-notice-prev-unknown",
		State:          pa.TurnUnknown,
		IdempotencyKey: "routine-prev-unknown",
		MemoryRevision: x.Memory.Revision,
		Instructions:   f.b.Instructions,
		Failure:        &pa.Failure{Code: pa.ExecutionEffectUnknown, Field: "execution"},
	}
	unknownMsg := pa.Message{ID: unknownTurn.MessageID, Fence: fence, TurnID: unknownTurn.ID, Kind: pa.NoticeMessage, Text: d.Name, At: finished}
	unknownRun := pa.RoutineRun{ID: "prev-unknown", RoutineID: d.ID, Source: "schedule", Key: f.b.Key, Project: f.b.Project, ConversationID: f.b.ConversationID, State: pa.TurnUnknown, TurnID: unknownTurn.ID, CreatedAt: f.now.Add(-2 * time.Minute), FinishedAt: &finished, TimeoutSeconds: 3600}
	f.commit(t, "prev-unknown-run", app.Mutation{Turn: &unknownTurn, Messages: []pa.Message{unknownMsg}, RoutineRun: &unknownRun})
	f.tick(t)
	s := f.receive(t)
	if !strings.HasPrefix(s.open.Bot.Key.BotID, "thread-routine-") {
		t.Fatalf("expected isolated routine worker despite prior unknown run, got %s", s.open.Bot.Key.BotID)
	}
	s.reply <- app.PromptResult{FinalText: "Routine ran after unknown"}
	f.idle(t)
	after := f.export(t)
	prevState := pa.TurnState("")
	for _, r := range after.RoutineRuns {
		if r.ID == "prev-unknown" {
			prevState = r.State
		}
	}
	if prevState != pa.TurnUnknown {
		t.Fatalf("historical routine run provenance changed: got %q, want unknown", prevState)
	}
}

func TestSettledHistoricalUnknownRoutineRunsDoNotBlockSchedule(t *testing.T) {
	f := newRoutineIsolationFixture(t)
	f.main(t)
	for _, field := range []string{"acknowledged", pa.RoutineRestartInterrupted} {
		t.Run(field, func(t *testing.T) {
			id := "hist-" + field
			d := f.schedule(t, id, pa.RoutineTrigger{Type: "once", At: f.now.UnixMilli()})
			x := f.export(t)
			fence := pa.Fence{Key: f.b.Key, Project: f.b.Project, ConversationID: f.b.ConversationID, BindingID: x.Conversation.BindingID, Generation: x.Conversation.Generation}
			finished := f.now.Add(-time.Minute)
			runID := "prev-" + id
			turn := pa.Turn{
				ID:             "routine-turn-" + runID,
				RoutineRunID:   runID,
				Fence:          fence,
				MessageID:      "routine-notice-" + runID,
				State:          pa.TurnFailed,
				IdempotencyKey: "routine-" + runID,
				Failure:        &pa.Failure{Code: pa.ExecutionEffectUnknown, Field: field},
			}
			msg := pa.Message{ID: turn.MessageID, Fence: fence, TurnID: turn.ID, Kind: pa.NoticeMessage, Text: d.Name, At: finished}
			run := pa.RoutineRun{ID: runID, RoutineID: d.ID, Source: "schedule", Key: f.b.Key, Project: f.b.Project, ConversationID: f.b.ConversationID, State: pa.TurnUnknown, TurnID: turn.ID, CreatedAt: f.now.Add(-2 * time.Minute), FinishedAt: &finished, TimeoutSeconds: 3600}
			f.commit(t, "seed-"+runID, app.Mutation{Turn: &turn, Messages: []pa.Message{msg}, RoutineRun: &run})
			f.tick(t)
			s := f.receive(t)
			if !strings.HasPrefix(s.open.Bot.Key.BotID, "thread-routine-") {
				t.Fatalf("expected isolated routine worker, got %s", s.open.Bot.Key.BotID)
			}
			s.reply <- app.PromptResult{FinalText: "ok"}
			f.idle(t)
		})
	}
}

func TestClosedRoutineWorkerAllowsNextScheduledRunAfterRestart(t *testing.T) {
	f := newRoutineIsolationFixture(t)
	f.main(t)
	f.schedule(t, "periodic", pa.RoutineTrigger{Type: "interval", Seconds: 60})
	f.tick(t)
	first := f.receive(t)
	workerKey := first.open.Bot.Key
	if err := f.r.CloseForRestart(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.r = f.newRuntime(t)
	if err := f.r.Recover(t.Context(), workerKey); err != nil {
		t.Fatal(err)
	}
	wTurn, err := f.s.Turn(t.Context(), workerKey, first.prompt.Turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if wTurn.State != pa.TurnFailed || wTurn.Failure == nil || wTurn.Failure.Field != pa.RoutineRestartInterrupted {
		t.Fatalf("expected closed routine worker turn to settle as routine_restart_interrupted, got %+v", wTurn)
	}
	// Parent RoutineRun and worker finish receipt both retain unknown provenance.
	afterRestart := f.export(t)
	if len(afterRestart.RoutineRuns) != 1 || afterRestart.RoutineRuns[0].ID != first.prompt.Turn.RoutineRunID || afterRestart.RoutineRuns[0].State != pa.TurnUnknown || afterRestart.RoutineRuns[0].Published {
		t.Fatalf("interrupted routine run provenance changed: %+v", afterRestart.RoutineRuns)
	}
	assertWorkerReceiptUnknown := func() {
		t.Helper()
		var effect pa.EffectState
		err := f.db.QueryRowContext(t.Context(), `SELECT json_extract(CAST(data AS TEXT), '$.state') FROM project_assistant_receipts
			WHERE machine=? AND bot=? AND operation='send' AND command_key=?`, workerKey.MachineID, workerKey.BotID, "runtime-finish-"+wTurn.ID).Scan(&effect)
		if err != nil || effect != pa.EffectUnknown {
			t.Fatalf("interrupted routine receipt = %q, %v", effect, err)
		}
	}
	assertWorkerReceiptUnknown()
	// Do not replay before the next scheduled occurrence.
	f.tick(t)
	select {
	case s := <-f.p.sent:
		t.Fatalf("interrupted routine replayed before next due: %+v", s.open)
	default:
	}
	// Run past MaxRetainedRoutineWorkers newer successful executions: the next
	// occurrence runs cleanly, and the restart-interrupted worker's turn and
	// EffectUnknown receipt must survive pruning.
	var firstSuccessWorker pa.BotKey
	for i := range pa.MaxRetainedRoutineWorkers + 2 {
		f.now = f.now.Add(61 * time.Second)
		f.tick(t)
		next := f.receive(t)
		if next.open.Bot.Key == workerKey || !strings.HasPrefix(next.open.Bot.Key.BotID, "thread-routine-") {
			t.Fatalf("run %d: expected a new worker, got %s", i, next.open.Bot.Key.BotID)
		}
		if i == 0 {
			firstSuccessWorker = next.open.Bot.Key
		}
		next.reply <- app.PromptResult{FinalText: fmt.Sprintf("Next run %d ok", i)}
		f.idle(t)
	}
	if _, err := f.s.Turn(t.Context(), workerKey, wTurn.ID); err != nil {
		t.Fatalf("restart-interrupted worker turn was pruned: %v", err)
	}
	assertWorkerReceiptUnknown()
	if _, err := f.s.Bot(t.Context(), firstSuccessWorker); pa.Code(err) != pa.NotFound {
		t.Fatalf("expected oldest normal terminal worker %s to be pruned, got %v", firstSuccessWorker.BotID, err)
	}
}

func TestLegacyUnknownWorkerRestartInterruptedDoesNotBlockSchedule(t *testing.T) {
	f := newRoutineIsolationFixture(t)
	f.main(t)
	f.schedule(t, "legacy-worker-restart", pa.RoutineTrigger{Type: "interval", Seconds: 60})
	f.tick(t)
	first := f.receive(t)
	workerKey := first.open.Bot.Key
	if err := f.r.CloseForRestart(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.r = f.newRuntime(t)
	if err := f.r.Recover(t.Context(), workerKey); err != nil {
		t.Fatal(err)
	}
	// Rewrite the worker turn and background task to the legacy 8c2f43191 shape:
	// TurnUnknown with Failure.Field=routine_restart_interrupted.
	if _, err := f.db.ExecContext(t.Context(), `UPDATE project_assistant_bot_facts
		SET data = json_set(CAST(data AS TEXT), '$.state', 'unknown')
		WHERE machine=? AND bot=? AND collection='Turns' AND member=?`,
		workerKey.MachineID, workerKey.BotID, first.prompt.Turn.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(t.Context(), `UPDATE project_assistant_background_tasks
		SET state='unknown' WHERE machine=? AND bot=? AND worker=?`,
		f.b.Key.MachineID, f.b.Key.BotID, workerKey.BotID); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(61 * time.Second)
	f.tick(t)
	second := f.receive(t)
	if second.open.Bot.Key == workerKey {
		t.Fatalf("expected new worker for upgraded legacy restart-interrupted worker")
	}
	second.reply <- app.PromptResult{FinalText: "ok"}
	f.idle(t)
}

func TestUnknownRoutineRunWithoutTurnOrMissingWorkerDoesNotBlockSchedule(t *testing.T) {
	for _, tc := range []struct {
		name        string
		turnID      string
		workerBotID string
	}{
		{name: "empty-turn-id", turnID: "", workerBotID: ""},
		{name: "missing-worker-turn", turnID: "routine-turn-gone", workerBotID: "thread-routine-gone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRoutineIsolationFixture(t)
			f.main(t)
			d := f.schedule(t, tc.name, pa.RoutineTrigger{Type: "once", At: f.now.UnixMilli()})
			finished := f.now.Add(-time.Minute)
			run := pa.RoutineRun{
				ID:             "prev-" + tc.name,
				RoutineID:      d.ID,
				Source:         "schedule",
				Key:            f.b.Key,
				Project:        f.b.Project,
				ConversationID: f.b.ConversationID,
				State:          pa.TurnUnknown,
				TurnID:         tc.turnID,
				WorkerBotID:    tc.workerBotID,
				CreatedAt:      finished.Add(-time.Minute),
				FinishedAt:     &finished,
				TimeoutSeconds: 3600,
			}
			f.commit(t, "seed-"+tc.name, app.Mutation{RoutineRun: &run})
			f.tick(t)
			next := f.receive(t)
			if !strings.HasPrefix(next.open.Bot.Key.BotID, "thread-routine-") {
				t.Fatalf("%s: expected new isolated worker, got %s", tc.name, next.open.Bot.Key.BotID)
			}
			next.reply <- app.PromptResult{FinalText: "ok"}
			f.idle(t)
		})
	}
}

func TestTimedOutUnknownWorkerDoesNotBlockNextScheduleOrTestRun(t *testing.T) {
	f := newRoutineIsolationFixture(t)
	f.main(t)
	p := installRoutineRetryProvider(t, f, "timeout")
	f.schedule(t, "worker-unknown", pa.RoutineTrigger{Type: "interval", Seconds: 60})
	f.tick(t)
	f.idle(t)
	x := f.export(t)
	if len(x.RoutineRuns) != 1 || x.RoutineRuns[0].State != pa.TurnUnknown || x.RoutineRuns[0].WorkerBotID == "" {
		t.Fatalf("expected timed-out worker run to remain unknown, got %+v", x.RoutineRuns)
	}
	firstRunID := x.RoutineRuns[0].ID
	workerKey := pa.BotKey{MachineID: f.b.Key.MachineID, BotID: x.RoutineRuns[0].WorkerBotID}

	// Do not replay the timed-out run before the next scheduled occurrence.
	f.tick(t)
	if p.opens.Load() != 1 {
		t.Fatalf("timed-out unknown run replayed before next due: opens=%d", p.opens.Load())
	}

	// Restore normal provider for subsequent runs; the next due occurrence runs
	// on a fresh isolated worker without requiring acknowledgement in the old worker.
	if err := f.r.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.r = f.newRuntime(t)
	f.now = f.now.Add(61 * time.Second)
	f.tick(t)
	second := f.receive(t)
	if second.open.Bot.Key == workerKey || !strings.HasPrefix(second.open.Bot.Key.BotID, "thread-routine-") {
		t.Fatalf("expected next scheduled run on a fresh worker, got %s", second.open.Bot.Key.BotID)
	}
	second.reply <- app.PromptResult{FinalText: "recovered"}
	f.idle(t)

	// An explicit test run also starts immediately despite the prior unknown run.
	defs := f.export(t).Routines
	if len(defs) != 1 {
		t.Fatalf("expected 1 routine definition, got %+v", defs)
	}
	testRun := pa.RoutineRun{
		ID:             "explicit-test-after-unknown",
		RoutineID:      defs[0].ID,
		Source:         "test",
		Key:            f.b.Key,
		Project:        f.b.Project,
		ConversationID: f.b.ConversationID,
		State:          pa.TurnQueued,
		CreatedAt:      f.now,
		TimeoutSeconds: 3600,
	}
	f.commit(t, "queue-test-after-unknown", app.Mutation{RoutineRun: &testRun})
	f.tick(t)
	third := f.receive(t)
	if third.open.Bot.Key == workerKey || !strings.HasPrefix(third.open.Bot.Key.BotID, "thread-routine-") {
		t.Fatalf("expected explicit test run on a fresh worker, got %s", third.open.Bot.Key.BotID)
	}
	third.reply <- app.PromptResult{FinalText: "test ok"}
	f.idle(t)

	// The timed-out run preserves its TurnUnknown provenance while newer runs succeeded.
	after := f.export(t)
	var sawFirstUnknown bool
	var succeededCount int
	for _, r := range after.RoutineRuns {
		if r.ID == firstRunID && r.State == pa.TurnUnknown && !r.Published {
			sawFirstUnknown = true
		}
		if r.ID != firstRunID && r.State == pa.TurnSucceeded {
			succeededCount++
		}
	}
	if !sawFirstUnknown || succeededCount != 2 {
		t.Fatalf("unexpected routine run states: %+v", after.RoutineRuns)
	}
}

func TestRoutineZeroEffectServiceFailureDoesNotBlockNextSchedule(t *testing.T) {
	for _, tc := range []struct {
		name            string
		noOutput        bool
		emitToolTrace   bool
		wantRunState    pa.TurnState
		wantFailureCode pa.ErrorCode
	}{
		{name: "zero-effect-settles-failed", noOutput: true, wantRunState: pa.TurnFailed, wantFailureCode: pa.Unsupported},
		{name: "partial-output-stays-unknown", noOutput: false, wantRunState: pa.TurnUnknown, wantFailureCode: pa.ExecutionEffectUnknown},
		{name: "tool-activity-stays-unknown", noOutput: true, emitToolTrace: true, wantRunState: pa.TurnUnknown, wantFailureCode: pa.ExecutionEffectUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRoutineIsolationFixture(t)
			f.main(t)
			f.schedule(t, "svc-"+tc.name, pa.RoutineTrigger{Type: "interval", Seconds: 60})
			f.tick(t)
			first := f.receive(t)
			if tc.emitToolTrace {
				if err := first.sink(first.promptCtx, app.ProtocolEvent{
					ID:     "trace-1",
					Fence:  first.prompt.Turn.Fence,
					TurnID: first.prompt.Turn.ID,
					Trace:  &pa.Trace{ID: "tool-1", TurnID: first.prompt.Turn.ID, Category: "tool_call", Text: "Run check"},
				}); err != nil {
					t.Fatal(err)
				}
			}
			first.err <- &app.PromptServiceFailure{
				Failure:  &app.ProviderFailure{Reason: app.ProviderOverloaded, Cause: &pa.Failure{Code: pa.Unsupported, Field: "prompt_service"}},
				NoOutput: tc.noOutput,
			}
			f.idle(t)
			x := f.export(t)
			if len(x.RoutineRuns) != 1 || x.RoutineRuns[0].State != tc.wantRunState {
				t.Fatalf("first run state = %+v, want %s", x.RoutineRuns, tc.wantRunState)
			}
			wx, err := f.s.Export(t.Context(), first.open.Bot.Key)
			if err != nil {
				t.Fatal(err)
			}
			if x.Bot.EngineLimit != nil || wx.Bot.EngineLimit != nil {
				t.Fatalf("service error must not mark engine quota limit: parent=%+v worker=%+v", x.Bot.EngineLimit, wx.Bot.EngineLimit)
			}
			if len(wx.Turns) != 1 || wx.Turns[0].Failure == nil ||
				wx.Turns[0].Failure.Code != tc.wantFailureCode || wx.Turns[0].Failure.Field != "provider_overloaded" {
				t.Fatalf("worker turn failure = %+v, want code=%s field=provider_overloaded", wx.Turns, tc.wantFailureCode)
			}
			// Regardless of whether the failed run stayed unknown or settled failed,
			// the next scheduled occurrence runs on a fresh isolated worker.
			f.now = f.now.Add(61 * time.Second)
			f.tick(t)
			second := f.receive(t)
			if second.open.Bot.Key == first.open.Bot.Key || !strings.HasPrefix(second.open.Bot.Key.BotID, "thread-routine-") {
				t.Fatalf("expected next scheduled run on fresh isolated worker, got %s", second.open.Bot.Key.BotID)
			}
			second.reply <- app.PromptResult{FinalText: "next ok"}
			f.idle(t)
		})
	}
}

func TestRoutineScheduleIsolationStorageFailureHaltsAndRollsBack(t *testing.T) {
	f := newRoutineIsolationFixture(t)
	f.main(t)
	f.exhausted(t)
	f.schedule(t, "b-healthy", pa.RoutineTrigger{Type: "interval", Seconds: 60})
	before := f.export(t)
	if _, err := f.db.Exec(`CREATE TRIGGER reject_schedule_failure BEFORE INSERT ON project_assistant_receipts WHEN NEW.command_key LIKE 'routine-due-%' BEGIN SELECT RAISE(ABORT,'fixture schedule storage failure'); END`); err != nil {
		t.Fatal(err)
	}
	err := f.r.Routines.TickRoutines(context.Background(), f.b.Key)
	if err == nil || !strings.Contains(err.Error(), "fixture schedule storage failure") {
		t.Fatalf("storage failure did not halt safely: %v", err)
	}
	if after := f.export(t); !reflect.DeepEqual(before, after) {
		t.Fatal("failed failure receipt consumed intent or admitted work")
	}
	select {
	case <-f.p.sent:
		t.Fatal("storage failure permitted another prompt")
	default:
	}
	if _, err = f.db.Exec(`DROP TRIGGER reject_schedule_failure`); err != nil {
		t.Fatal(err)
	}
	f.tick(t)
	s := f.receive(t)
	s.reply <- app.PromptResult{}
	f.idle(t)
}

func TestIsolatedRoutineReplyIsDeliveredToNextResumedAndFreshMainTurns(t *testing.T) {
	f := newRoutineIsolationFixture(t)
	f.main(t)

	// Run an isolated scheduled routine that posts its report to the main chat.
	d := f.schedule(t, "weekly-metrics", pa.RoutineTrigger{Type: "once", At: f.now.UnixMilli()})
	f.tick(t)
	rs := f.receive(t)
	if rs.open.Bot.Key.BotID != "thread-routine-"+rs.prompt.Turn.RoutineRunID || rs.open.Binding.SessionSlot != "" || rs.open.Resume {
		t.Fatalf("expected isolated routine worker session, got open=%+v", rs.open)
	}
	const reportText = "本週工作量測短報做不出來：clawdline metrics work 指令還沒上線。"
	rs.reply <- app.PromptResult{FinalText: reportText}
	f.idle(t)

	// Person follows up directly in main chat without quoting: main-A resumes
	// AND receives the missed routine report as quoted historical output.
	f.submit(t, "為什麼指令還沒上線？ 是否可以去上線")
	ms := f.receive(t)
	if !ms.open.Resume || ms.open.Binding.NativeSessionID != "main-A" || ms.open.Binding.SessionSlot != "" {
		t.Fatalf("expected resumed main-A session, got open=%+v", ms.open)
	}
	if !strings.Contains(ms.prompt.Text, reportText) || !strings.Contains(ms.prompt.Text, d.Name) ||
		!strings.Contains(ms.prompt.Text, "Quoted historical output only") ||
		!strings.Contains(ms.prompt.Text, "為什麼指令還沒上線？ 是否可以去上線") {
		t.Fatalf("resumed main prompt missed isolated routine output: %q", ms.prompt.Text)
	}
	ms.reply <- app.PromptResult{FinalText: "我來查 clawdline metrics work 為何尚未上線。"}
	f.idle(t)

	// Next follow-up on main-A does not repeat the already-delivered report.
	f.submit(t, "查得如何？")
	ms2 := f.receive(t)
	if !ms2.open.Resume || ms2.open.Binding.NativeSessionID != "main-A" {
		t.Fatalf("expected resumed main-A on second follow-up, got open=%+v", ms2.open)
	}
	if strings.Contains(ms2.prompt.Text, reportText) || strings.Contains(ms2.prompt.Text, "Quoted historical output only") {
		t.Fatalf("second resumed prompt repeated routine catch-up: %q", ms2.prompt.Text)
	}
	ms2.reply <- app.PromptResult{FinalText: "還沒合進 main。"}
	f.idle(t)

	// A fresh main session (e.g. after fixed instructions change) also retains
	// the isolated routine report in SessionHandoff continuation.
	f.now = f.now.Add(time.Minute)
	bot, err := f.s.Bot(context.Background(), f.b.Key)
	if err != nil {
		t.Fatal(err)
	}
	bot.Instructions.Revision++
	bot.Instructions.Text = "Updated standing instructions"
	bot.Version++
	f.commit(t, "edit-instructions", app.Mutation{Bot: &bot})

	f.submit(t, "摘要剛剛短報提到的指令")
	fresh := f.receive(t)
	if fresh.open.Resume || fresh.prompt.Handoff == nil {
		t.Fatalf("expected fresh session with handoff after instruction edit, got resume=%v handoff=%v", fresh.open.Resume, fresh.prompt.Handoff != nil)
	}
	opening, err := fresh.prompt.Handoff.Opening(fresh.prompt.Turn, fresh.prompt.Context)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(opening, reportText) || !strings.Contains(opening, "為什麼指令還沒上線？") {
		t.Fatalf("fresh handoff opening lost routine report or main chat: %q", opening)
	}
	fresh.reply <- app.PromptResult{FinalText: "短報提到的是 clawdline metrics work。"}
	f.idle(t)
}

func TestFollowUpRoutineAllowsSteerWhileIsolatedRoutineQueues(t *testing.T) {
	f := newRoutineIsolationFixture(t)
	f.main(t)

	fence := func(t *testing.T) pa.Fence {
		t.Helper()
		x := f.export(t)
		return pa.Fence{Key: f.b.Key, Project: f.b.Project, ConversationID: f.b.ConversationID, BindingID: x.Conversation.BindingID, Generation: x.Conversation.Generation}
	}
	turnByID := func(t *testing.T, id string) pa.Turn {
		t.Helper()
		turn, err := f.s.Turn(context.Background(), f.b.Key, id)
		if err != nil {
			t.Fatal(err)
		}
		return turn
	}
	scheduleFollowUp := func(t *testing.T, id string) {
		t.Helper()
		d := pa.Routine{
			ID: id, Key: f.b.Key, Project: f.b.Project, ConversationID: f.b.ConversationID,
			Name: id, Title: id, Instruction: "Check " + id, TimeoutSeconds: 3600,
			Enabled: true, DefinitionVersion: 1, Version: 1, FollowUp: true, MemoryRevision: 1,
		}
		d, err := pa.SetRoutineSchedule(d, pa.Routine{}, []pa.RoutineTrigger{{Type: "once", At: f.now.UnixMilli()}}, f.now.Add(-time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		f.commit(t, "save-"+id, app.Mutation{Routine: &d})
	}

	// 1. Real follow-up routine runs on main session (SessionSlot == "", Resume == true).
	scheduleFollowUp(t, "followup-steer")
	f.tick(t)
	fs := f.receive(t)
	if !fs.open.Resume || fs.open.Binding.SessionSlot != "" || fs.prompt.Turn.RoutineRunID == "" {
		t.Fatalf("expected main-session follow-up routine, got open=%+v turn=%+v", fs.open, fs.prompt.Turn)
	}

	// Auto-steer into the running follow-up routine succeeds.
	autoRec, err := f.r.Submit(context.Background(), app.Submission{
		Command:        routineIsolationCommand(f.b.Key, pa.SendOperation, "auto-steer-fu"),
		Message:        pa.SendMessage{Fence: fence(t), Text: "adjust follow-up task"},
		Feature:        pa.FeatureState{Enabled: true},
		Source:         f.source(),
		AuthorityCheck: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if turn := turnByID(t, autoRec.ResourceID); fs.steered.Load() != 1 || turn.State != pa.TurnSucceeded || turn.JoinedTurnID != fs.prompt.Turn.ID {
		t.Fatalf("auto-steer during follow-up = state:%s joined:%q fallback:%q steered=%d", turn.State, turn.JoinedTurnID, turn.SteerFallback, fs.steered.Load())
	}

	// Queued network request must be refused on manual SendNow during the follow-up routine.
	netRec, err := f.r.Submit(context.Background(), app.Submission{
		Command: routineIsolationCommand(f.b.Key, pa.SendOperation, "net-during-fu"),
		Message: pa.SendMessage{Fence: fence(t), Text: "peer network request"},
		Feature: pa.FeatureState{Enabled: true},
		Source:  f.source(),
		Notice:  true,
		Network: &pa.NetworkWork{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.SendNow(context.Background(), app.SendNowRequest{
		Command: routineIsolationCommand(f.b.Key, pa.SendNowOperation, "now-net-fu"),
		Fence:   fence(t),
		TurnID:  netRec.ResourceID,
	}); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("manual SendNow on queued network turn during follow-up = %v, want pa.ScopeDenied", err)
	}

	// Queued secret handoff reply must stay standalone on auto-steer and manual SendNow.
	secOffer := pa.PermissionOffer{
		ID:              "secret-fu-1",
		Fence:           fence(t),
		NativeRequestID: "secret-native-fu-1",
		State:           pa.PermissionResolved,
		ExpiresAt:       f.now.Add(time.Hour),
		Kind:            pa.SecretHandoffOfferKind,
		SecretHandoff:   &pa.SecretHandoffRequest{Label: "API Key", Reason: "Deploy", Status: pa.SecretHandoffStatusReceived},
	}
	secRec, err := f.r.Submit(context.Background(), app.Submission{
		Command:        routineIsolationCommand(f.b.Key, pa.SendOperation, "secret-during-fu"),
		Message:        pa.SendMessage{Fence: fence(t), Text: "secret handed off"},
		Feature:        pa.FeatureState{Enabled: true},
		Source:         f.source(),
		Decision:       &secOffer,
		AuthorityCheck: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if turn := turnByID(t, secRec.ResourceID); fs.steered.Load() != 1 || turn.State != pa.TurnQueued {
		t.Fatalf("secret handoff auto-steered into follow-up: %+v steered=%d", turn, fs.steered.Load())
	}
	if rec, err := f.r.SendNow(context.Background(), app.SendNowRequest{
		Command: routineIsolationCommand(f.b.Key, pa.SendNowOperation, "now-secret-fu"),
		Fence:   fence(t),
		TurnID:  secRec.ResourceID,
	}); err != nil || rec.State != pa.EffectAccepted {
		t.Fatalf("manual SendNow on secret handoff = %+v %v", rec, err)
	}
	if turn := turnByID(t, secRec.ResourceID); fs.steered.Load() != 1 || turn.State != pa.TurnQueued || turn.SteerFallback != pa.SteerFallbackScope {
		t.Fatalf("secret handoff after SendNow = %+v steered=%d, want queued/scope", turn, fs.steered.Load())
	}

	// Unqueue the synthetic empty network turn so only the follow-up and secret handoff run.
	if _, err := f.r.Stop(context.Background(), app.StopRequest{
		Command: routineIsolationCommand(f.b.Key, pa.StopOperation, "unqueue-net-fu"),
		Fence:   fence(t),
		TurnID:  netRec.ResourceID,
	}); err != nil {
		t.Fatal(err)
	}
	fs.reply <- app.PromptResult{FinalText: "follow-up adjusted"}
	f.receive(t).reply <- app.PromptResult{FinalText: "secret handled"}
	f.idle(t)

	// 2. Queue-mode Bot allows explicit manual SendNow into a real follow-up routine.
	bot, err := f.s.Bot(context.Background(), f.b.Key)
	if err != nil {
		t.Fatal(err)
	}
	bot.ReplyInput = pa.ReplyInputQueue
	bot.Version++
	f.commit(t, "set-queue-mode", app.Mutation{Bot: &bot})

	f.now = f.now.Add(time.Minute)
	scheduleFollowUp(t, "followup-manual-sendnow")
	f.tick(t)
	fs2 := f.receive(t)
	qRec, err := f.r.Submit(context.Background(), app.Submission{
		Command:        routineIsolationCommand(f.b.Key, pa.SendOperation, "queued-for-sendnow"),
		Message:        pa.SendMessage{Fence: fence(t), Text: "send now into follow-up"},
		Feature:        pa.FeatureState{Enabled: true},
		Source:         f.source(),
		AuthorityCheck: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if turn := turnByID(t, qRec.ResourceID); turn.State != pa.TurnQueued || fs2.steered.Load() != 0 {
		t.Fatalf("queue-mode message should wait before SendNow: %+v steered=%d", turn, fs2.steered.Load())
	}
	nowRec, err := f.r.SendNow(context.Background(), app.SendNowRequest{
		Command: routineIsolationCommand(f.b.Key, pa.SendNowOperation, "now-fu-2"),
		Fence:   fence(t),
		TurnID:  qRec.ResourceID,
	})
	if err != nil || nowRec.State != pa.EffectDelivered {
		t.Fatalf("manual SendNow into follow-up = %+v %v", nowRec, err)
	}
	if turn := turnByID(t, qRec.ResourceID); fs2.steered.Load() != 1 || turn.State != pa.TurnSucceeded || turn.JoinedTurnID != fs2.prompt.Turn.ID {
		t.Fatalf("turn after manual SendNow into follow-up = %+v steered=%d", turn, fs2.steered.Load())
	}
	fs2.reply <- app.PromptResult{FinalText: "follow-up done"}
	f.idle(t)

	// 3. Real isolated scheduled routine runs on its own worker thread, so main chat
	// runs immediately in parallel AND the routine worker itself accepts in-thread steering.
	bot, err = f.s.Bot(context.Background(), f.b.Key)
	if err != nil {
		t.Fatal(err)
	}
	bot.ReplyInput = pa.ReplyInputSteer
	bot.Version++
	f.commit(t, "set-steer-mode", app.Mutation{Bot: &bot})

	f.now = f.now.Add(time.Minute)
	f.schedule(t, "isolated-scheduled", pa.RoutineTrigger{Type: "once", At: f.now.UnixMilli()})
	f.tick(t)
	rs := f.receive(t)
	if rs.open.Bot.Key.BotID != "thread-routine-"+rs.prompt.Turn.RoutineRunID || rs.open.Binding.SessionSlot != "" || rs.open.Resume {
		t.Fatalf("expected isolated routine worker session, got open=%+v", rs.open)
	}
	// Main chat message runs immediately in parallel on main-A without waiting for the routine.
	mainRec, err := f.r.Submit(context.Background(), app.Submission{
		Command:        routineIsolationCommand(f.b.Key, pa.SendOperation, "during-isolated"),
		Message:        pa.SendMessage{Fence: fence(t), Text: "runs in parallel on main session"},
		Feature:        pa.FeatureState{Enabled: true},
		Source:         f.source(),
		AuthorityCheck: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	ms := f.receive(t)
	if ms.open.Bot.Key != f.b.Key || !ms.open.Resume || ms.open.Binding.NativeSessionID != "main-A" || ms.prompt.Turn.ID != mainRec.ResourceID {
		t.Fatalf("main chat did not run in parallel while isolated routine ran: open=%+v turn=%+v", ms.open, ms.prompt.Turn)
	}
	// User can also steer directly into the running routine worker inside its own thread.
	wx, err := f.s.Export(context.Background(), rs.open.Bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	workerFence := pa.Fence{Key: rs.open.Bot.Key, Project: f.b.Project, ConversationID: wx.Conversation.ID, BindingID: wx.Conversation.BindingID, Generation: wx.Conversation.Generation}
	wSteerRec, err := f.r.Submit(context.Background(), app.Submission{
		Command:        routineIsolationCommand(rs.open.Bot.Key, pa.SendOperation, "steer-routine-worker"),
		Message:        pa.SendMessage{Fence: workerFence, Text: "adjust this routine run"},
		Feature:        pa.FeatureState{Enabled: true},
		Source:         f.source(),
		AuthorityCheck: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	wTurn, err := f.s.Turn(context.Background(), rs.open.Bot.Key, wSteerRec.ResourceID)
	if err != nil {
		t.Fatal(err)
	}
	if rs.steered.Load() != 1 || wTurn.State != pa.TurnSucceeded || wTurn.JoinedTurnID != rs.prompt.Turn.ID {
		t.Fatalf("in-thread steer into routine worker = %+v steered=%d", wTurn, rs.steered.Load())
	}
	ms.reply <- app.PromptResult{FinalText: "main chat done"}
	rs.reply <- app.PromptResult{FinalText: "isolated done"}
	f.idle(t)
}
