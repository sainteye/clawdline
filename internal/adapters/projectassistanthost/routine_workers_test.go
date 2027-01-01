package projectassistanthost

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	store "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestRoutineWorkerProgressAndToolBoundary(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	b := f.create(t, "worker-progress")

	if _, err := f.send(t, b, "setup"); err != nil {
		t.Fatal(err)
	}
	main := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	mainTools := main.q.Tools.(app.RoutineTools)
	paused := false
	own, err := mainTools.Routines(ctx, app.RoutineRequest{Action: "save", IdempotencyKey: "own", Name: "Own", Instruction: "Check own", IntervalSeconds: 3600, Enabled: &paused})
	if err != nil {
		t.Fatal(err)
	}
	other, err := mainTools.Routines(ctx, app.RoutineRequest{Action: "save", IdempotencyKey: "other", Name: "Other", Instruction: "Check other", IntervalSeconds: 3600, Enabled: &paused})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = mainTools.Routines(ctx, app.RoutineRequest{Action: "test", IdempotencyKey: "run-own", ID: own.ID}); err != nil {
		t.Fatal(err)
	}
	main.reply <- app.PromptResult{}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	if err = f.h.engine.Routines.TickRoutines(ctx, b.Key); err != nil {
		t.Fatal(err)
	}
	worker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	if !strings.HasPrefix(worker.q.Bot.Key.BotID, "thread-routine-") {
		t.Fatalf("expected routine worker, got %s", worker.q.Bot.Key.BotID)
	}

	vis := worker.q.Tools.(interface{ ToolVisible(string) bool })
	for _, visible := range []string{"read_progress", "save_progress", "notify_person", "send_message", "send_file"} {
		if !vis.ToolVisible(visible) {
			t.Errorf("routine worker missing visible tool %q", visible)
		}
	}
	for _, hidden := range []string{"save_routine", "delete_routine", "enable_routine", "test_run_routine", "list_routines", "follow_up", "cancel_follow_up", "dispatch_work"} {
		if vis.ToolVisible(hidden) {
			t.Errorf("routine worker should hide tool %q", hidden)
		}
	}

	wTools := worker.q.Tools.(app.RoutineTools)
	// Scoped read/save on own routine succeeds.
	if _, err = wTools.Routines(ctx, app.RoutineRequest{Action: "save_progress", IdempotencyKey: "p1", ID: own.ID, Content: "step 1 done"}); err != nil {
		t.Fatalf("routine worker save_progress own = %v", err)
	}
	got, err := wTools.Routines(ctx, app.RoutineRequest{Action: "read_progress", ID: own.ID})
	if err != nil || got.Progress == nil || *got.Progress != "step 1 done" {
		t.Fatalf("routine worker read_progress own = %+v %v", got, err)
	}
	// Another routine ID or definition mutation is refused.
	if _, err = wTools.Routines(ctx, app.RoutineRequest{Action: "save_progress", IdempotencyKey: "p-other", ID: other.ID, Content: "hijack"}); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("routine worker save_progress other = %v, want pa_scope_denied", err)
	}
	if _, err = wTools.Routines(ctx, app.RoutineRequest{Action: "save", IdempotencyKey: "mutate", Name: "Bad", Instruction: "Bad", IntervalSeconds: 3600}); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("routine worker save_routine = %v, want pa_scope_denied", err)
	}
	if _, err = wTools.Routines(ctx, app.RoutineRequest{Action: "follow_up", IdempotencyKey: "fu", Title: "Later", Content: "check", Minutes: 5}); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("routine worker follow_up = %v, want pa_scope_denied", err)
	}

	// Explicit send_message is mirrored once to parent without duplicate fallback.
	nTools := worker.q.Tools.(app.NativeTools)
	if err = nTools.SendMessage(ctx, "n1", "Routine alert"); err != nil {
		t.Fatalf("routine worker send_message = %v", err)
	}

	worker.reply <- app.PromptResult{FinalText: "Should not duplicate explicit notice"}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	// Parent chat receives the mirrored explicit message once, without duplicate fallback.
	x, err := f.h.store.Export(ctx, b.Key)
	if err != nil {
		t.Fatal(err)
	}
	var mirrored, dupFallback int
	for _, m := range x.Messages {
		if m.Text == "Routine alert" && strings.HasPrefix(m.ID, "routine-pub-") {
			mirrored++
		}
		if m.Text == "Should not duplicate explicit notice" {
			dupFallback++
		}
	}
	if mirrored != 1 || dupFallback != 0 {
		t.Fatalf("parent routine publications mirrored=%d dupFallback=%d", mirrored, dupFallback)
	}
}

func TestRoutineWorkerFileOutputSurvivesWorkerPruning(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	f.o.Outputs = store.Outputs{Dir: t.TempDir()}
	f.start(t)
	f.enable(t)
	b := f.create(t, "worker-output")

	if _, err := f.send(t, b, "setup"); err != nil {
		t.Fatal(err)
	}
	main := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	mainTools := main.q.Tools.(app.RoutineTools)
	paused := false
	saved, err := mainTools.Routines(ctx, app.RoutineRequest{Action: "save", IdempotencyKey: "def", Name: "Media", Instruction: "Send file", IntervalSeconds: 3600, Enabled: &paused})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = mainTools.Routines(ctx, app.RoutineRequest{Action: "test", IdempotencyKey: "run-0", ID: saved.ID}); err != nil {
		t.Fatal(err)
	}
	main.reply <- app.PromptResult{}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	if err = f.h.engine.Routines.TickRoutines(ctx, b.Key); err != nil {
		t.Fatal(err)
	}
	firstWorker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)

	// Write a real file inside the project directory and publish via send_file.
	filePath := filepath.Join(firstWorker.q.Directory, "sample.txt")
	if err = os.WriteFile(filePath, []byte("durable routine output bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	outTools := firstWorker.q.Tools.(app.OutputTools)
	out, err := outTools.PublishOutput(ctx, "file-1", app.OutputRequest{Path: filePath, Name: "sample.txt"})
	if err != nil {
		t.Fatalf("routine worker send_file = %v", err)
	}
	firstWorker.reply <- app.PromptResult{FinalText: "Done"}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	// Locate the mirrored output card on parent.
	px, err := f.h.store.Export(ctx, b.Key)
	if err != nil {
		t.Fatal(err)
	}
	var parentMsgID string
	for _, m := range px.Messages {
		if m.Output != nil && m.Output.ID == out.ID {
			parentMsgID = m.ID
			break
		}
	}
	if parentMsgID == "" {
		t.Fatalf("parent chat missing mirrored send_file output %s", out.ID)
	}

	// Run MaxRetainedRoutineWorkers + 2 more test runs to trigger pruning of firstWorker.
	service, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= pa.MaxRetainedRoutineWorkers+2; i++ {
		px, err = f.h.store.Export(ctx, b.Key)
		if err != nil {
			t.Fatal(err)
		}
		fence := pa.Fence{Key: b.Key, Project: b.Project, ConversationID: b.ConversationID, BindingID: px.Conversation.BindingID, Generation: px.Conversation.Generation}
		if _, err = service.HumanRoutine(ctx, app.HumanRoutineCommand{
			Command:          pa.Command{Key: b.Key, Operation: pa.EditOperation, IdempotencyKey: fmt.Sprintf("prune-run-%d", i)},
			Fence:            fence,
			ExpectedRevision: px.Routines[0].Version,
			Request:          app.RoutineRequest{Action: "test", IdempotencyKey: fmt.Sprintf("prune-run-%d", i), ID: saved.ID},
		}); err != nil {
			t.Fatalf("test run %d: %v", i, err)
		}
		if err = f.h.engine.Routines.TickRoutines(ctx, b.Key); err != nil {
			t.Fatalf("tick %d: %v", i, err)
		}
		w := fixtureReceive(t, f.p.sessions)
		fixtureReceive(t, f.p.sent)
		w.reply <- app.PromptResult{FinalText: fmt.Sprintf("run %d ok", i)}
		fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
	}

	// Verify oldest routine worker was pruned to MaxRetainedRoutineWorkers.
	var retained int
	if err = f.o.Database.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_background_tasks
		WHERE machine=? AND bot=? AND json_extract(CAST(data AS TEXT),'$.routine') IS NOT NULL`,
		b.Key.MachineID, b.Key.BotID).Scan(&retained); err != nil {
		t.Fatal(err)
	}
	if retained > pa.MaxRetainedRoutineWorkers {
		t.Fatalf("retained routine workers = %d, want <= %d", retained, pa.MaxRetainedRoutineWorkers)
	}
	if _, err = f.h.store.Bot(ctx, firstWorker.q.Bot.Key); pa.Code(err) != pa.NotFound {
		t.Fatalf("expected pruned first routine worker to be deleted, got err=%v", err)
	}

	// Parent output card and its bytes MUST still resolve and read cleanly after worker pruning!
	read, err := service.Output(ctx, b.Key, b.ConversationID, parentMsgID, out.ID, "")
	if err != nil {
		t.Fatalf("parent Service.Output after worker pruning = %v", err)
	}
	blobKey := read.BlobKey
	if blobKey.BotID == "" {
		blobKey = b.Key
	}
	chunk, err := f.o.Outputs.Chunk(ctx, blobKey, read.Output, 0)
	if err != nil || string(chunk) != "durable routine output bytes" {
		t.Fatalf("parent output bytes after worker pruning = %q %v", string(chunk), err)
	}
}

func TestRoutineWorkerRunsWhileParentBusyAndPreservesWebhookCoalescing(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	b := f.create(t, "parallel-webhook")

	// Start a long-running user turn on parent main chat.
	if _, err := f.send(t, b, "long-user-turn"); err != nil {
		t.Fatal(err)
	}
	main := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)

	// Save a webhook routine while parent is busy.
	mainTools := main.q.Tools.(app.RoutineTools)
	enabled := true
	saved, err := mainTools.Routines(ctx, app.RoutineRequest{
		Action: "save", IdempotencyKey: "save-hook", Name: "Hook", Instruction: "Handle hook",
		Triggers: []pa.RoutineTrigger{{Type: "webhook"}}, Enabled: &enabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	deliver := func(id string) app.RoutineDeliveryResult {
		t.Helper()
		res, err := service.ReceiveRoutineHook(ctx, saved.ID,
			func(string) (app.RoutineDelivery, error) {
				return app.RoutineDelivery{DeliveryID: id, Event: pa.RoutineEvent{"source": "webhook", "event": "push"}}, nil
			},
			func(context.Context, pa.BotKey, pa.ProjectScope) error { return nil },
		)
		if err != nil {
			t.Fatalf("deliver %s: %v", id, err)
		}
		return res
	}

	// First webhook runs immediately on a routine worker even though parent main chat is still busy!
	d1 := deliver("deliv-1")
	if err = f.h.engine.Routines.TickRoutines(ctx, b.Key); err != nil {
		t.Fatal(err)
	}
	w1 := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	if !strings.HasPrefix(w1.q.Bot.Key.BotID, "thread-routine-") {
		t.Fatalf("webhook routine did not run on isolated worker while parent busy: %s", w1.q.Bot.Key.BotID)
	}

	// While run 1 is active, two more webhook deliveries coalesce into ONE waiting candidate (no routine_busy).
	d2 := deliver("deliv-2")
	d3 := deliver("deliv-3")
	if d2.RunID == d1.RunID || d3.RunID != d2.RunID {
		t.Fatalf("webhook coalescing broken while worker active: d1=%+v d2=%+v d3=%+v", d1, d2, d3)
	}

	// Finish main user turn and first routine worker; coalesced run 2 keeps Coalesced.Count == 1.
	main.reply <- app.PromptResult{FinalText: "main finished"}
	w1.reply <- app.PromptResult{FinalText: "hook 1 done"}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	_, runs, err := f.h.store.Routines(ctx, b.Key)
	if err != nil {
		t.Fatal(err)
	}
	foundCoalesced := false
	for _, r := range runs {
		if r.ID == d2.RunID && r.Coalesced != nil && r.Coalesced.Count == 1 {
			foundCoalesced = true
		}
	}
	if !foundCoalesced {
		t.Fatalf("expected coalesced run %s with count=1, got %+v", d2.RunID, runs)
	}
}

func TestWebhookRoutineUnknownDoesNotBlockNewDeliveries(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	now := time.Now()
	f.o.Clock = func() time.Time { return now }
	f.start(t)
	f.enable(t)
	b := f.create(t, "webhook-unknown")

	if _, err := f.send(t, b, "setup"); err != nil {
		t.Fatal(err)
	}
	main := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	mainTools := main.q.Tools.(app.RoutineTools)
	enabled := true
	saved, err := mainTools.Routines(ctx, app.RoutineRequest{
		Action: "save", IdempotencyKey: "save-hook", Name: "Hook", Instruction: "Handle hook",
		Triggers: []pa.RoutineTrigger{{Type: "webhook"}}, Enabled: &enabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	main.reply <- app.PromptResult{FinalText: "ready"}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	service, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	tryDeliver := func(id string) (app.RoutineDeliveryResult, error) {
		return service.ReceiveRoutineHook(ctx, saved.ID,
			func(string) (app.RoutineDelivery, error) {
				return app.RoutineDelivery{DeliveryID: id, Event: pa.RoutineEvent{"source": "webhook", "event": "push"}}, nil
			},
			func(context.Context, pa.BotKey, pa.ProjectScope) error { return nil },
		)
	}

	// First delivery ends in TurnUnknown on its isolated worker.
	firstRes, err := tryDeliver("deliv-unknown-1")
	if err != nil || firstRes.RunID == "" {
		t.Fatalf("first delivery failed: res=%+v err=%v", firstRes, err)
	}
	if err := f.h.engine.Routines.TickRoutines(ctx, b.Key); err != nil {
		t.Fatal(err)
	}
	wSess := fixtureReceive(t, f.p.sessions)
	_ = fixtureReceive(t, f.p.sent)
	wKey := wSess.q.Bot.Key
	wSess.failPrompt = true
	wSess.reply <- app.PromptResult{}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	// Redelivering the same delivery ID replays the original unknown run ID without enqueuing a new run.
	replayRes, err := tryDeliver("deliv-unknown-1")
	if err != nil || replayRes.RunID != firstRes.RunID {
		t.Fatalf("expected same delivery replay to return %s, got res=%+v err=%v", firstRes.RunID, replayRes, err)
	}

	// A new distinct delivery is accepted even while the prior worker turn stays TurnUnknown.
	secondRes, err := tryDeliver("deliv-after-unknown")
	if err != nil || secondRes.RunID == "" || secondRes.RunID == firstRes.RunID {
		t.Fatalf("expected new webhook delivery to succeed after unknown run, got res=%+v err=%v", secondRes, err)
	}
	// Advance past webhook coalescing window so the new run starts on a fresh isolated worker.
	now = now.Add(time.Hour + time.Second)
	if err := f.h.engine.Routines.TickRoutines(ctx, b.Key); err != nil {
		t.Fatal(err)
	}
	wSess2 := fixtureReceive(t, f.p.sessions)
	_ = fixtureReceive(t, f.p.sent)
	if wSess2.q.Bot.Key == wKey {
		t.Fatalf("expected second webhook delivery to launch on a new worker, got %s", wSess2.q.Bot.Key.BotID)
	}
	wSess2.reply <- app.PromptResult{FinalText: "handled"}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
}

func TestRoutineWorkerUnknownPublishesParentNoticeAndReadRoutinesMetadata(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	b := f.create(t, "routine-unknown-meta")

	if _, err := f.send(t, b, "setup"); err != nil {
		t.Fatal(err)
	}
	mainSess := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	mainTools := mainSess.q.Tools.(app.RoutineTools)
	enabled := true
	saved, err := mainTools.Routines(ctx, app.RoutineRequest{
		Action:         "save",
		IdempotencyKey: "save-unknown-meta",
		Name:           "Hourly audit",
		Instruction:    "Audit queue",
		Triggers:       []pa.RoutineTrigger{{Type: "webhook"}},
		TimeoutSeconds: 3600,
		Enabled:        &enabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	mainSess.reply <- app.PromptResult{FinalText: "ready"}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	service, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.ReceiveRoutineHook(ctx, saved.ID,
		func(string) (app.RoutineDelivery, error) {
			return app.RoutineDelivery{DeliveryID: "deliv-unknown-1", Event: pa.RoutineEvent{"source": "webhook", "event": "push"}}, nil
		},
		func(context.Context, pa.BotKey, pa.ProjectScope) error { return nil },
	); err != nil {
		t.Fatal(err)
	}
	if err := f.h.engine.Routines.TickRoutines(ctx, b.Key); err != nil {
		t.Fatal(err)
	}
	wSess := fixtureReceive(t, f.p.sessions)
	_ = fixtureReceive(t, f.p.sent)
	wKey := wSess.q.Bot.Key
	wSess.failPrompt = true
	wSess.reply <- app.PromptResult{}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	// Parent chat must receive a language-neutral routine_unknown notice.
	x, err := f.h.store.Export(ctx, b.Key)
	if err != nil {
		t.Fatal(err)
	}
	if len(x.RoutineRuns) != 1 || x.RoutineRuns[0].State != pa.TurnUnknown {
		t.Fatalf("expected 1 unknown routine run, got %+v", x.RoutineRuns)
	}
	run := x.RoutineRuns[0]
	foundNotice := false
	for _, msg := range x.Messages {
		if msg.ID == "routine-unknown-"+run.ID && msg.Kind == pa.NoticeMessage && msg.Notice != nil &&
			msg.Notice.Key == pa.NoticeRoutineUnknown && msg.Notice.Cause == run.TaskID && msg.Notice.TaskTitle == "Hourly audit" {
			foundNotice = true
			break
		}
	}
	if !foundNotice {
		t.Fatalf("expected routine_unknown notice in parent chat, got messages: %+v", x.Messages)
	}

	// ReadRoutines does not mark the definition blocked_unknown (future runs
	// continue normally) while exposing task/worker provenance so the history
	// panel still links directly to the unknown run's worker thread.
	views, err := store.NewReadViews(f.o.Database)
	if err != nil {
		t.Fatal(err)
	}
	defsPage, err := views.ReadRoutines(ctx, app.RoutineQuery{
		Key: b.Key, Project: b.Project, ConversationID: b.ConversationID, AuthorizationBinding: "auth", PageSize: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if defsPage.BlockedUnknown[saved.ID] {
		t.Fatalf("expected BlockedUnknown[%s]=false, got %+v", saved.ID, defsPage.BlockedUnknown)
	}
	runsPage, err := views.ReadRoutines(ctx, app.RoutineQuery{
		Key: b.Key, Project: b.Project, ConversationID: b.ConversationID, RoutineID: saved.ID, AuthorizationBinding: "auth", PageSize: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(runsPage.Runs) != 1 || runsPage.Runs[0].UnresolvedUnknown || !runsPage.Runs[0].WorkerAvailable ||
		runsPage.Runs[0].Run.TaskID != run.TaskID || runsPage.Runs[0].Run.WorkerBotID != wKey.BotID {
		t.Fatalf("unexpected runs page after unknown run: %+v", runsPage.Runs)
	}
	rosterPage, err := views.ReadRoster(ctx, app.RosterQuery{
		Request: pa.RosterRequest{MachineID: b.Key.MachineID}, ReaderID: "reader-1", AuthorizationBinding: "auth", ByteLimit: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	var parentRow *pa.BotSummary
	for i := range rosterPage.Frame.Changes {
		if s := rosterPage.Frame.Changes[i].Summary; s != nil && s.Bot.Key == b.Key {
			parentRow = s
			break
		}
	}
	if parentRow == nil || parentRow.LatestMessageNotice == nil ||
		parentRow.LatestMessageNotice.Key != pa.NoticeRoutineUnknown || parentRow.LatestMessageNotice.TaskTitle != "Hourly audit" {
		t.Fatalf("expected roster latest_message_notice routine_unknown, got %+v", parentRow)
	}

	// Acknowledge in the worker thread and confirm blocked/unresolved flags clear
	// while historical TaskID, WorkerBotID, and TurnUnknown provenance remain intact.
	wx, err := f.h.store.Export(ctx, wKey)
	if err != nil {
		t.Fatal(err)
	}
	wFence := pa.Fence{Key: wKey, Project: b.Project, ConversationID: wx.Conversation.ID, BindingID: wx.Conversation.BindingID, Generation: wx.Conversation.Generation}
	if _, err := f.h.engine.Submit(ctx, app.Submission{
		Command: pa.Command{Key: wKey, Operation: pa.SendOperation, IdempotencyKey: "ack-unknown-worker", ContentHash: fmt.Sprintf("%x", sha256.Sum256([]byte("ack-unknown-worker")))},
		Message: pa.SendMessage{Fence: wFence, Text: "ack"},
		Feature: pa.FeatureState{Enabled: true},
		Source:  pa.SourceStatus{MachineID: b.Key.MachineID, State: pa.SourceOnline, Access: pa.Interactive, Readable: true, Writable: true, Fresh: true},
	}); err != nil {
		t.Fatal(err)
	}
	ackSess := fixtureReceive(t, f.p.sessions)
	_ = fixtureReceive(t, f.p.sent)
	ackSess.reply <- app.PromptResult{FinalText: "acknowledged"}
	fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })

	defsAfter, err := views.ReadRoutines(ctx, app.RoutineQuery{
		Key: b.Key, Project: b.Project, ConversationID: b.ConversationID, AuthorizationBinding: "auth", PageSize: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if defsAfter.BlockedUnknown[saved.ID] {
		t.Fatalf("expected BlockedUnknown[%s]=false after acknowledgement, got %+v", saved.ID, defsAfter.BlockedUnknown)
	}
	runsAfter, err := views.ReadRoutines(ctx, app.RoutineQuery{
		Key: b.Key, Project: b.Project, ConversationID: b.ConversationID, RoutineID: saved.ID, AuthorizationBinding: "auth", PageSize: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(runsAfter.Runs) != 1 || runsAfter.Runs[0].UnresolvedUnknown || !runsAfter.Runs[0].WorkerAvailable ||
		runsAfter.Runs[0].Run.State != pa.TurnUnknown || runsAfter.Runs[0].Run.TaskID != run.TaskID || runsAfter.Runs[0].Run.WorkerBotID != wKey.BotID {
		t.Fatalf("unexpected runs page after acknowledgement: %+v", runsAfter.Runs)
	}

	// Once a historical worker aggregate is removed (as happens past MaxRetainedRoutineWorkers
	// for normal runs), WorkerAvailable reports false while keeping historical IDs.
	if _, err := f.o.Database.ExecContext(ctx, `DELETE FROM project_assistant_bots WHERE machine=? AND bot=?`, wKey.MachineID, wKey.BotID); err != nil {
		t.Fatal(err)
	}
	runsPruned, err := views.ReadRoutines(ctx, app.RoutineQuery{
		Key: b.Key, Project: b.Project, ConversationID: b.ConversationID, RoutineID: saved.ID, AuthorizationBinding: "auth", PageSize: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(runsPruned.Runs) != 1 || runsPruned.Runs[0].WorkerAvailable ||
		runsPruned.Runs[0].Run.TaskID != run.TaskID || runsPruned.Runs[0].Run.WorkerBotID != wKey.BotID {
		t.Fatalf("expected WorkerAvailable=false after worker deletion, got %+v", runsPruned.Runs)
	}
}
