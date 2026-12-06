package projectassistant

import (
	"strings"
	"testing"
	"time"
)

func TestPlanRoutineWebhookAllowsOneRunPerInterval(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	done := func(created time.Time) RoutineRun {
		at := created.Add(time.Minute)
		return RoutineRun{ID: "done", RoutineID: "r", Source: "webhook", State: TurnSucceeded, TurnID: "t", CreatedAt: created, FinishedAt: &at}
	}
	interval := MinRoutineWebhookIntervalSeconds * time.Second

	if p := PlanRoutineWebhook("r", nil, now); p.Fold != nil || p.Busy || !p.NotBefore.IsZero() {
		t.Fatalf("first event should start now: %+v", p)
	}
	recent := done(now.Add(-10 * time.Minute))
	if p := PlanRoutineWebhook("r", []RoutineRun{recent}, now); !p.NotBefore.Equal(recent.CreatedAt.Add(interval)) {
		t.Fatalf("event inside the interval should wait for its end: %+v", p)
	}
	old := done(now.Add(-interval - time.Second))
	if p := PlanRoutineWebhook("r", []RoutineRun{old}, now); !p.NotBefore.IsZero() {
		t.Fatalf("event after the interval should start now: %+v", p)
	}
	other := recent
	other.RoutineID = "other"
	if p := PlanRoutineWebhook("r", []RoutineRun{other}, now); !p.NotBefore.IsZero() {
		t.Fatalf("another routine's run must not delay this one: %+v", p)
	}
	schedule := recent
	schedule.Source = "schedule"
	if p := PlanRoutineWebhook("r", []RoutineRun{schedule}, now); !p.NotBefore.IsZero() {
		t.Fatalf("a scheduled run must not delay webhook events: %+v", p)
	}
	cancelled := RoutineRun{RoutineID: "r", Source: "webhook", State: TurnCancelled, CreatedAt: now.Add(-time.Minute)}
	if p := PlanRoutineWebhook("r", []RoutineRun{cancelled}, now); !p.NotBefore.IsZero() {
		t.Fatalf("a run cancelled before it started must not delay the next: %+v", p)
	}
	running := RoutineRun{ID: "running", RoutineID: "r", Source: "webhook", State: TurnRunning, TurnID: "t", CreatedAt: now.Add(-5 * time.Minute)}
	if p := PlanRoutineWebhook("r", []RoutineRun{running}, now); p.Busy || p.Fold != nil || !p.NotBefore.Equal(running.CreatedAt.Add(interval)) {
		t.Fatalf("an event during a running run should queue one run after the interval: %+v", p)
	}
	waiting := RoutineRun{ID: "waiting", RoutineID: "r", Source: "webhook", State: TurnQueued, CreatedAt: now, NotBefore: now.Add(time.Hour)}
	if p := PlanRoutineWebhook("r", []RoutineRun{running, waiting}, now); p.Fold == nil || p.Fold.ID != "waiting" {
		t.Fatalf("an event should join the waiting run: %+v", p)
	}
	admitted := waiting
	admitted.TurnID = "t"
	if p := PlanRoutineWebhook("r", []RoutineRun{admitted}, now); !p.Busy {
		t.Fatalf("an admitted run must not change under the Bot: %+v", p)
	}
	scheduled := RoutineRun{ID: "s", RoutineID: "r", Source: "schedule", State: TurnQueued, CreatedAt: now}
	if p := PlanRoutineWebhook("r", []RoutineRun{scheduled}, now); !p.Busy {
		t.Fatalf("a queued scheduled run holds the pending slot: %+v", p)
	}
}

func TestRoutineCoalescedKeepsNewestWithinBounds(t *testing.T) {
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	var c *RoutineCoalesced
	for i := range MaxRoutineCoalescedEvents + 5 {
		c = c.Fold(RoutineEvent{"n": i}, at.Add(time.Duration(i)*time.Second))
	}
	if c.Count != MaxRoutineCoalescedEvents+5 || len(c.Events) != MaxRoutineCoalescedEvents || c.Events[0]["n"] != 5 || !c.FirstAt.Equal(at) {
		t.Fatalf("kept the wrong events: count %d, kept %d, oldest %v", c.Count, len(c.Events), c.Events[0]["n"])
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("x", MaxRoutineCoalescedEventBytes/3)
	c = nil
	for range 4 {
		c = c.Fold(RoutineEvent{"text": big}, at)
	}
	if c.Count != 4 || len(c.Events) != 2 || routineEventsBytes(c.Events) > MaxRoutineCoalescedEventBytes {
		t.Fatalf("byte bound not kept: count %d, kept %d, bytes %d", c.Count, len(c.Events), routineEventsBytes(c.Events))
	}
	if err := (&RoutineCoalesced{Count: 1, FirstAt: at, LastAt: at, Events: []RoutineEvent{{}, {}}}).Validate(); err == nil {
		t.Fatal("kept more events than counted")
	}
}
