package projectassistant

import (
	"context"
	"strings"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Proves that a finished task's work-result delivery is not head-of-line
// blocked by an earlier queued reminder for another stalled task or by a
// future-scheduled routine run in the same Bot conversation.
func TestFinishedWorkResultJumpsAheadOfQueuedReminderAndFutureRoutine(t *testing.T) {
	f := newRuntimeFixture(t)
	originReceipt, err := f.submit(t, "Dispatch two tasks", "origin")
	if err != nil {
		t.Fatal(err)
	}
	originPrompt := receivePrompt(t, f.provider)
	origin, err := f.store.Turn(context.Background(), f.key, originReceipt.ResourceID)
	if err != nil {
		t.Fatal(err)
	}

	task1 := pa.WorkLink{
		ID: "task-stalled", TaskID: "task-stalled", Title: "Stalled worker",
		TurnID: origin.ID, Fence: origin.Fence, State: pa.WorkExecuting,
	}
	task2 := pa.WorkLink{
		ID: "task-finished", TaskID: "task-finished", Title: "Finished worker",
		TurnID: origin.ID, Fence: origin.Fence, State: pa.WorkCompleted,
		ResultMessageID: "work-result-task-finished",
	}
	reminderMsg := workerReminderMessagePrefix + task1.TaskID + "-r1-10"
	futureRunID := "routine-future-1"
	now := time.Now()
	f.store.mu.Lock()
	f.store.work = append(f.store.work, task1, task2)
	f.store.messages = append(f.store.messages,
		pa.Message{ID: reminderMsg, Seq: int64(len(f.store.messages) + 1), Fence: origin.Fence, TurnID: origin.ID, Kind: pa.WorkMessage, Text: "Worker stalled", At: now},
		pa.Message{ID: task2.ResultMessageID, Seq: int64(len(f.store.messages) + 2), Fence: origin.Fence, TurnID: origin.ID, Kind: pa.WorkMessage, Text: "Task 2 finished cleanly.", At: now},
	)
	f.store.routineRuns = append(f.store.routineRuns, pa.RoutineRun{
		ID: futureRunID, Key: f.key, RoutineID: "routine-1",
		State: pa.TurnQueued, NotBefore: now.Add(time.Hour),
	})
	futureTurn := pa.Turn{
		ID: "turn-future-routine", Fence: origin.Fence, MessageID: reminderMsg,
		State: pa.TurnQueued, Origin: pa.HostNoticeOrigin, RoutineRunID: futureRunID,
		IdempotencyKey: "routine-run-future",
	}
	f.store.turns[futureTurn.ID] = futureTurn
	f.store.order = append(f.store.order, futureTurn.ID)
	f.store.mu.Unlock()

	// Enqueue Task 1's reminder BEFORE Task 2's finished work-result review while
	// the origin turn is still running.
	if err := f.r.WakeWorkerReminder(t.Context(), task1, reminderMsg, pa.FeatureState{Enabled: true}, f.source); err != nil {
		t.Fatalf("WakeWorkerReminder: %v", err)
	}
	if err := f.r.WakeWorkCompletion(t.Context(), task2, pa.FeatureState{Enabled: true}, f.source); err != nil {
		t.Fatalf("WakeWorkCompletion: %v", err)
	}

	// Complete the running origin turn.
	f.provider.session().reply <- PromptResult{FinalText: "Dispatched both."}
	awaitTurn(t, f, originPrompt.Turn.ID, pa.TurnSucceeded)

	// Next turn executed MUST be Task 2's finished result review — ahead of
	// Task 1's earlier reminder and unblocked by the future routine run.
	first := receivePrompt(t, f.provider)
	if !pa.IsWorkResultTurn(first.Turn) || !strings.Contains(first.Text, "Finished worker") {
		t.Fatalf("first dequeued turn after origin = %s (%q), want finished work result for task-finished", first.Turn.IdempotencyKey, first.Text)
	}
	f.provider.session().reply <- PromptResult{FinalText: "Reviewed finished task."}
	awaitTurn(t, f, first.Turn.ID, pa.TurnSucceeded)

	// Then Task 1's reminder runs after Task 2's result.
	second := receivePrompt(t, f.provider)
	if !pa.IsWorkReminderTurn(second.Turn) {
		t.Fatalf("second dequeued turn = %s, want worker reminder for task-stalled", second.Turn.IdempotencyKey)
	}
	f.provider.session().reply <- PromptResult{FinalText: "Checked stalled task."}
	awaitTurn(t, f, second.Turn.ID, pa.TurnSucceeded)

	// Future routine turn stays queued (not started early).
	if ft, err := f.store.Turn(context.Background(), f.key, futureTurn.ID); err != nil || ft.State != pa.TurnQueued {
		t.Fatalf("future routine turn = %+v %v, want queued", ft, err)
	}
}
