package schedulestore_test

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/schedulestore"
	"github.com/sainteye/clawdline/internal/adapters/store"
)

func TestConcurrentWebhookBindHasOneFreshRequest(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// Queue every caller before letting any insert run.
	writer := st.DB().Writer()
	blocker, err := writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	before := writer.Stats().WaitCount
	const callers = 8
	type result struct {
		bind schedulestore.WebhookBind
		err  error
	}
	results := make(chan result, callers)
	schedules := schedulestore.New(st.DB())
	now := time.Now()
	for range callers {
		go func() {
			bind, err := schedules.BeginWebhookBind(ctx, "request", "digest", now)
			results <- result{bind, err}
		}()
	}
	for writer.Stats().WaitCount-before < callers && ctx.Err() == nil {
		runtime.Gosched()
	}
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}

	var fresh, pending int
	for range callers {
		r := <-results
		switch {
		case r.err != nil:
			t.Errorf("begin: %v", r.err)
		case r.bind.Fresh:
			fresh++
		case r.bind.Pending:
			pending++
		default:
			t.Errorf("unexpected bind: %+v", r.bind)
		}
	}
	if fresh != 1 || pending != callers-1 {
		t.Fatalf("fresh=%d pending=%d, want 1 and %d", fresh, pending, callers-1)
	}
}

// A sighting half a second into a schedule's own minute must not be stored as
// that minute: the occurrence would then not be before its sighting, and the
// row would fire on sight.
func TestSightingIsRoundedUp(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	nine := time.Date(2026, 9, 18, 9, 0, 0, 0, time.Local)
	if err := schedulestore.New(st.DB()).CreateScheduleFile(ctx, "a", []byte("{}"), nine.Add(400*time.Millisecond), time.Time{}); err != nil {
		t.Fatal(err)
	}
	f, ok, err := schedulestore.New(st.DB()).ScheduleFileByID(ctx, "a")
	if err != nil || !ok {
		t.Fatalf("read back: %v %v", ok, err)
	}
	if !nine.Before(f.FirstSeen) {
		t.Errorf("first_seen %v is not after the 09:00 occurrence it was sighted inside", f.FirstSeen)
	}
}

// One occurrence is claimed once: a second claimant — another pass, a manual
// run, a second daemon on the same state — is told it lost.
func TestOccurrenceIsClaimedOnce(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	fire := time.Date(2026, 9, 18, 9, 0, 0, 0, time.Local)
	if err := schedulestore.New(st.DB()).CreateScheduleFile(ctx, "a", []byte("{}"), fire.Add(-time.Hour), time.Time{}); err != nil {
		t.Fatal(err)
	}
	first, err := schedulestore.New(st.DB()).ClaimScheduleFire(ctx, "a", fire)
	if err != nil || !first {
		t.Fatalf("first claim: %v %v", first, err)
	}
	if again, _ := schedulestore.New(st.DB()).ClaimScheduleFire(ctx, "a", fire); again {
		t.Error("the same occurrence was claimed twice")
	}
	if err := schedulestore.New(st.DB()).RestoreScheduleFire(ctx, "a", fire, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if back, _ := schedulestore.New(st.DB()).ClaimScheduleFire(ctx, "a", fire); !back {
		t.Error("an occurrence handed back could not be claimed again")
	}
}

// A schedule moved to another machine is deleted here, and its webhook moves
// with it (docs/schedules.md, "Moving a schedule"). The binding must go with
// the schedule: a row naming a deleted schedule would refuse the same hook
// when it is moved back and bound to the new copy (`binding_conflict`). A
// daemon older than this left such rows behind, so a bind replaces a binding
// whose schedule no longer exists instead of refusing on it.
func TestAWebhookBindingLeavesWithItsSchedule(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	at := time.Date(2026, 9, 26, 9, 0, 0, 0, time.Local)
	hook := "swh_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, id := range []string{"first", "second", "third"} {
		if err := schedulestore.New(st.DB()).CreateScheduleFile(ctx, id, []byte("{}"), at, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := schedulestore.New(st.DB()).BindScheduleWebhook(ctx, hook, "first", "", at); err != nil {
		t.Fatal(err)
	}
	if gone, err := schedulestore.New(st.DB()).DeleteScheduleFile(ctx, "first"); err != nil || !gone {
		t.Fatalf("delete: %v %v", gone, err)
	}
	if _, bound, err := schedulestore.New(st.DB()).ScheduleForWebhook(ctx, hook); err != nil || bound {
		t.Fatalf("the deleted schedule's hook is still bound here: %v %v", bound, err)
	}
	if err := schedulestore.New(st.DB()).BindScheduleWebhook(ctx, hook, "second", "", at); err != nil {
		t.Fatalf("the hook could not be bound again after its schedule was deleted: %v", err)
	}

	// A binding an older daemon left behind: its schedule row is gone, the
	// binding is not.
	if _, err := st.DB().Writer().ExecContext(ctx, `DELETE FROM schedule_files WHERE id = 'second'`); err != nil {
		t.Fatal(err)
	}
	if err := schedulestore.New(st.DB()).BindScheduleWebhook(ctx, hook, "third", "", at); err != nil {
		t.Fatalf("a binding to a deleted schedule refused the hook: %v", err)
	}
	if scheduleID, _, _ := schedulestore.New(st.DB()).ScheduleForWebhook(ctx, hook); scheduleID != "third" {
		t.Fatalf("hook is bound to %q, want third", scheduleID)
	}
	// A hook bound to a schedule that still exists is still refused.
	if err := schedulestore.New(st.DB()).CreateScheduleFile(ctx, "fourth", []byte("{}"), at, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := schedulestore.New(st.DB()).BindScheduleWebhook(ctx, hook, "fourth", "", at); err != schedulestore.ErrBindingConflict {
		t.Fatalf("a hook bound to a live schedule was taken: %v", err)
	}
}
