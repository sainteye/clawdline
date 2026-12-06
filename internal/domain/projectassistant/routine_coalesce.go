package projectassistant

import (
	"encoding/json"
	"slices"
	"time"
)

// A webhook routine starts at most one run per interval. A sender that fires
// many events in a burst (a misconfigured alert or mail forward) gets one
// waiting run that carries them, instead of one model turn per event.
const (
	MinRoutineWebhookIntervalSeconds = 60 * 60
	MaxRoutineCoalescedEvents        = 9
	MaxRoutineCoalescedEventBytes    = 128 << 10
	MaxRoutineCoalescedCount         = 1 << 20
	// RoutineBurstNoticeEvents is the folded count at which the run tells the
	// Bot the volume is unusual so it can warn the person about the trigger.
	RoutineBurstNoticeEvents = 20
)

// RoutineCoalesced records the deliveries folded into a waiting webhook run
// after its first event (RoutineRun.Event). Events keeps only the most recent
// within MaxRoutineCoalescedEvents and MaxRoutineCoalescedEventBytes; Count
// keeps every one.
type RoutineCoalesced struct {
	Count   int            `json:"count"`
	FirstAt time.Time      `json:"first_at"`
	LastAt  time.Time      `json:"last_at"`
	Events  []RoutineEvent `json:"events,omitempty"`
}

// Fold returns a copy of c with e added at time at. The receiver is unchanged.
func (c *RoutineCoalesced) Fold(e RoutineEvent, at time.Time) *RoutineCoalesced {
	out := &RoutineCoalesced{Count: 1, FirstAt: at, LastAt: at, Events: []RoutineEvent{e}}
	if c != nil {
		out.Count = min(c.Count+1, MaxRoutineCoalescedCount)
		out.FirstAt = c.FirstAt
		out.Events = append(slices.Clone(c.Events), e)
	}
	for len(out.Events) > MaxRoutineCoalescedEvents || len(out.Events) > 0 && routineEventsBytes(out.Events) > MaxRoutineCoalescedEventBytes {
		out.Events = out.Events[1:]
	}
	return out
}

// Validate refuses a record that the bounds above could not have produced.
func (c *RoutineCoalesced) Validate() error {
	if c == nil {
		return nil
	}
	if c.Count < 1 || c.Count > MaxRoutineCoalescedCount || len(c.Events) > c.Count || len(c.Events) > MaxRoutineCoalescedEvents || c.FirstAt.IsZero() || c.LastAt.Before(c.FirstAt) || routineEventsBytes(c.Events) > MaxRoutineCoalescedEventBytes {
		return fail(Invalid, "routine_coalesced")
	}
	return nil
}

func routineEventsBytes(events []RoutineEvent) int {
	n := 0
	for _, e := range events {
		raw, err := json.Marshal(e)
		if err != nil {
			return MaxRoutineCoalescedEventBytes + 1
		}
		n += len(raw)
	}
	return n
}

// EligibleAt is when the run could first start: its creation, or a later
// NotBefore set for coalescing or a safe retry.
func (r RoutineRun) EligibleAt() time.Time {
	if r.NotBefore.After(r.CreatedAt) {
		return r.NotBefore
	}
	return r.CreatedAt
}

// RoutineWebhookPlan says where one accepted delivery goes.
type RoutineWebhookPlan struct {
	// Fold is the waiting webhook run that absorbs the delivery.
	Fold *RoutineRun
	// Busy means another queued run already holds the routine's one pending
	// slot and cannot absorb a webhook event.
	Busy bool
	// NotBefore is the start time for a new run; zero starts it now.
	NotBefore time.Time
}

// PlanRoutineWebhook places a delivery for routine id. A queued webhook run
// that has not been admitted absorbs it. Otherwise a new run starts no
// earlier than the interval after the latest webhook run became eligible.
// A run cancelled before it started does not count against the interval.
func PlanRoutineWebhook(id string, runs []RoutineRun, now time.Time) RoutineWebhookPlan {
	var last time.Time
	for _, run := range runs {
		if run.RoutineID != id {
			continue
		}
		if run.State == TurnQueued {
			if run.Source == "webhook" && run.TurnID == "" {
				r := run
				return RoutineWebhookPlan{Fold: &r}
			}
			return RoutineWebhookPlan{Busy: true}
		}
		if run.Source != "webhook" || run.State == TurnCancelled && run.TurnID == "" {
			continue
		}
		if at := run.EligibleAt(); at.After(last) {
			last = at
		}
	}
	if last.IsZero() {
		return RoutineWebhookPlan{}
	}
	if next := last.Add(MinRoutineWebhookIntervalSeconds * time.Second); next.After(now) {
		return RoutineWebhookPlan{NotBefore: next}
	}
	return RoutineWebhookPlan{}
}
