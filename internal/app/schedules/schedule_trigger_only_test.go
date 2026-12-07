package schedules

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/schedulestore"
)

// C5 end to end through the book: a trigger-only schedule is made by the
// form, listed as trigger-only with no next fire, never fired or reported
// missed by the clock across a week, run by hand while enabled, and refused
// by hand once disabled.
func TestATriggerOnlyScheduleIsRunOnlyByHand(t *testing.T) {
	f, audit := permissionFixture(t)
	ctx := context.Background()
	device := ScheduleAuthority{}
	notices := 0
	f.book.Notify = func(context.Context, string, string, string) { notices++ }

	if r := f.book.Create(ctx, formBody(map[string]any{"trigger_only": true}), device); r.Code != "bad_request" {
		t.Fatalf("trigger_only beside a time was not refused: %+v", r)
	}
	body := formBody(map[string]any{"trigger_only": true})
	delete(body, "at")
	delete(body, "days")
	id := madeID(t, f.book.Create(ctx, body, device))

	rows, err := f.book.List(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("list: %v %v", rows, err)
	}
	if rows[0]["trigger_only"] != true || rows[0]["next_fire"] != nil {
		t.Fatalf("list row: %v", rows[0])
	}
	record, _, _ := f.book.Detail(ctx, id)
	if when, _ := record["when"].(map[string]any); len(when) != 1 || when["trigger_only"] != true {
		t.Fatalf("detail when: %v", record["when"])
	}

	start := f.at()
	for now := start; now.Before(start.Add(7 * 24 * time.Hour)); now = now.Add(23 * time.Minute) {
		f.set(now)
		if p := f.book.Beat(ctx); p.Considered != 1 || p.Due != 0 || p.Fired != 0 {
			t.Fatalf("the clock fired a trigger-only schedule at %s: %+v", now, p)
		}
	}
	for _, line := range *audit {
		if line["event"] == "orchestrator.schedule.skipped" {
			t.Fatalf("the clock recorded a trigger-only schedule: %v", line)
		}
	}
	if notices != 0 || len(f.runs(t, id)) != 0 {
		t.Fatalf("after a week: %d notices, %d runs", notices, len(f.runs(t, id)))
	}

	if r := f.book.Run(ctx, id); r.Code != "" {
		t.Fatalf("a manual run of an enabled trigger-only schedule: %s %s", r.Code, r.Message)
	}
	if got := len(f.runs(t, id)); got != 1 {
		t.Fatalf("runs after a manual run: %d", got)
	}

	disabled := formBody(map[string]any{"trigger_only": true, "enabled": false})
	delete(disabled, "at")
	delete(disabled, "days")
	if r := f.book.Update(ctx, id, disabled, device); r.Code != "" {
		t.Fatalf("disable: %s %s", r.Code, r.Message)
	}
	if r := f.book.Run(ctx, id); r.Code != "schedule_disabled" {
		t.Fatalf("a manual run of a disabled trigger-only schedule: %+v", r)
	}

	// A save gives it a time back, and takes it away again.
	if r := f.book.Update(ctx, id, formBody(nil), device); r.Code != "" {
		t.Fatalf("back to a time: %s %s", r.Code, r.Message)
	}
	if rows, _ := f.book.List(ctx); rows[0]["trigger_only"] != nil || rows[0]["next_fire"] == nil {
		t.Fatalf("after a time was given back: %v", rows[0])
	}
}

// The original Session edit was valid, but the executor was already bound
// to a Cloud clock. A valid user authorization cannot grant a second clock.
func TestABoundScheduleChecksItsClockBeforeTakingLocalTime(t *testing.T) {
	for _, tc := range []struct {
		name    string
		managed bool
		err     error
		code    string
	}{
		{name: "Cloud clock with a public hook", managed: true, code: "schedule_cloud_clock"},
		{name: "Cloud unavailable", err: errors.New("offline"), code: "schedule_clock_unavailable"},
		{name: "ordinary public hook"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := permissionFixture(t)
			ctx := context.Background()
			id := madeID(t, f.book.Create(ctx, triggerOnlyForm(), ScheduleAuthority{}))
			hook := "swh_" + strings.Repeat("a", 26)
			if err := schedulestore.New(f.st.DB()).BindScheduleWebhook(ctx, hook, id, "", f.at()); err != nil {
				t.Fatal(err)
			}
			f.book.SetScheduleClockLookup(func(_ context.Context, received string) (bool, error) {
				if received != hook {
					t.Fatalf("looked up hook %q, want %q", received, hook)
				}
				return tc.managed, tc.err
			})
			body := formBody(map[string]any{"at": "18:00", "every_days": 3, "start": "2026-09-19", "time_zone": "UTC"})
			delete(body, "days")
			reply := f.book.Update(ctx, id, body, ScheduleAuthority{Run: "person-approved-run", Session: "relaying-session"})
			if reply.Code != tc.code {
				t.Fatalf("schedule update: %+v, want %q", reply, tc.code)
			}
			record, found, err := f.book.Detail(ctx, id)
			if err != nil || !found || record["webhook_hook_id"] != hook {
				t.Fatalf("schedule lost its binding: %v %v %v", found, err, record)
			}
			f.set(time.Date(2026, 9, 19, 20, 10, 0, 0, time.UTC))
			pulse := f.book.Beat(ctx)
			if tc.code == "" {
				if record["next_fire"] == nil || pulse.Fired != 1 {
					t.Fatalf("the ordinary schedule did not catch up: %+v %v", pulse, record)
				}
			} else if record["trigger_only"] != true || pulse.Fired != 0 {
				t.Fatalf("a refused save left a local clock: %+v %v", pulse, record)
			}
		})
	}
}

func TestACloudClockReservationSupersedesAnInFlightLocalSave(t *testing.T) {
	f, _ := permissionFixture(t)
	ctx := context.Background()
	id := madeID(t, f.book.Create(ctx, triggerOnlyForm(), ScheduleAuthority{}))
	if err := schedulestore.New(f.st.DB()).BindScheduleWebhook(ctx, "swh_"+strings.Repeat("a", 26), id, "", f.at()); err != nil {
		t.Fatal(err)
	}
	f.book.SetScheduleClockLookup(func(context.Context, string) (bool, error) {
		// Cloud's old reply races with the editor reserving the host executor.
		body := triggerOnlyForm()
		body["cloud_clock"] = true
		if reply := f.book.Update(ctx, id, body, ScheduleAuthority{}); !reply.OK() {
			t.Fatalf("Cloud reservation: %+v", reply)
		}
		return false, nil
	})
	if reply := f.book.Update(ctx, id, formBody(nil), ScheduleAuthority{}); reply.Code != "stale_write" {
		t.Fatalf("the stale reply overwrote the Cloud reservation: %+v", reply)
	}
	f.book.SetScheduleClockLookup(nil)
	if reply := f.book.Update(ctx, id, triggerOnlyForm(), ScheduleAuthority{Run: "edit only the executor"}); !reply.OK() {
		t.Fatalf("a safe edit could not preserve the reservation: %+v", reply)
	}
	if reply := f.book.Update(ctx, id, formBody(nil), ScheduleAuthority{}); reply.Code != "schedule_cloud_clock" {
		t.Fatalf("the durable Cloud reservation was lost without a Cloud connection: %+v", reply)
	}
	record, found, err := f.book.Detail(ctx, id)
	if err != nil || !found || record["cloud_clock"] != true || record["next_fire"] != nil {
		t.Fatalf("protected executor: %v, found=%v, err=%v", record, found, err)
	}
}

func triggerOnlyForm() map[string]any {
	body := formBody(map[string]any{"trigger_only": true})
	delete(body, "at")
	delete(body, "days")
	return body
}
