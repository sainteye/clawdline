package schedules

import (
	"context"

	"github.com/sainteye/clawdline/internal/domain/schedule"
)

// SetScheduleClockLookup installs the machine-authenticated ownership read.
func (b *ScheduleBook) SetScheduleClockLookup(lookup func(context.Context, string) (bool, error)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cloudClockLookup = lookup
}

func cloudClockOwnsSchedule() ScheduleReply {
	return refusedSchedule(409, "schedule_cloud_clock",
		"Clawdline Cloud owns this schedule's timing. Open the schedule in Clawdline Cloud to change when it runs.")
}

func scheduleClockUnavailable() ScheduleReply {
	return refusedSchedule(503, "schedule_clock_unavailable",
		"This machine could not verify who keeps time for this schedule. Retry when Clawdline Cloud is available.")
}

// localClockRefusal runs only when a save would give a trigger-only schedule
// a local time. Legacy executors can have a public webhook as well as a Cloud
// clock. Their binding alone does not say who owns their timing.
func (b *ScheduleBook) localClockRefusal(ctx context.Context, existing held) ScheduleReply {
	if existing.f.CloudClock {
		return cloudClockOwnsSchedule()
	}
	if !existing.s.When.TriggerOnly {
		return ScheduleReply{}
	}
	id := existing.s.ID
	hook, bound, err := b.Store.ScheduleWebhook(ctx, id)
	if err != nil {
		return scheduleClockUnavailable()
	}
	if !bound {
		return ScheduleReply{}
	}
	lookup := b.cloudClockLookup
	if lookup == nil {
		return scheduleClockUnavailable()
	}
	// Do not hold up the scheduler or unrelated writes while Cloud answers.
	managed, lookupErr := func() (bool, error) {
		b.mu.Unlock()
		defer b.mu.Lock()
		return lookup(ctx, hook)
	}()
	if lookupErr != nil {
		return scheduleClockUnavailable()
	}
	if managed {
		return cloudClockOwnsSchedule()
	}
	currentHook, stillBound, err := b.Store.ScheduleWebhook(ctx, id)
	if err != nil {
		return scheduleClockUnavailable()
	}
	if !stillBound || currentHook != hook {
		return refusedSchedule(409, "stale_write", "The schedule changed while its clock was checked. Reload it before saving again.")
	}
	return ScheduleReply{}
}

// Update is `updateSchedule`: a save rewrites the whole file from the body a
// create takes, carrying `created_at`, the fields no form can show, and — only
// when the firing times did not move — `when_changed_at` and `fired_at`.
func (b *ScheduleBook) Update(ctx context.Context, id string, body map[string]any, authority ScheduleAuthority) ScheduleReply {
	if authority.Machine {
		if r := b.MachineRefusal(ctx, "PATCH", id, body); r != nil {
			return *r
		}
	}
	if _, named := body["template"]; named {
		return refusedSchedule(400, "bad_request",
			"template is taken when a schedule is made; a save keeps the stored template fields itself.")
	}
	// On the dispatch lane: a save that lands while an occurrence is being
	// dispatched would otherwise race the one-shot's `fired_at` stamp.
	b.mu.Lock()
	defer b.mu.Unlock()
	existing, ok, err := b.named(ctx, id)
	if err != nil {
		return refusedSchedule(500, "store_unreadable", "The schedule could not be read.")
	}
	if !ok {
		return refusedSchedule(404, "not_found", "No schedule named that")
	}
	claimClock, claimsClock := body["cloud_clock"]
	if claimsClock {
		if claimClock != true || body["trigger_only"] != true {
			return refusedSchedule(400, "bad_request", "cloud_clock must be true and requires trigger_only.")
		}
		if authority.Run != "" || authority.Machine {
			return refusedSchedule(403, "schedule_clock_needs_device", "Set Cloud clock ownership from the schedule editor in Clawdline Cloud.")
		}
		delete(body, "cloud_clock")
	}
	cloudClock := existing.f.CloudClock || claimsClock
	carried, _ := existing.obj["task"].(map[string]any)
	// A client from before time_zone does not know how to echo it. Keep the
	// stored zone on such a save instead of moving the schedule to the machine
	// clock. A client that intentionally changes it names the new zone.
	if _, named := body["time_zone"]; !named && existing.s.TimeZone != "" {
		body["time_zone"] = existing.s.TimeZone
	}
	// The same for a client from before archive_codex_conversation: its save
	// keeps what the file says rather than turning the archive off.
	if _, named := body[archiveCodexKey]; !named && existing.s.ArchiveCodexConversation {
		body[archiveCodexKey] = true
	}
	obj, made, refusal := b.build(ctx, body, id, existing.s.CreatedAt, carried)
	if refusal != nil {
		return *refusal
	}
	if refusal := permissionRefusal(authority, obj, carried); refusal != nil {
		return *refusal
	}
	if !made.When.TriggerOnly {
		if refusal := b.localClockRefusal(ctx, existing); !refusal.OK() {
			return refusal
		}
	}
	moves := !made.When.Same(existing.s.When) || made.TimeZone != existing.s.TimeZone
	if made.When.Once() != existing.s.When.Once() {
		if existing.s.When.On != nil {
			return refusedScheduleRaw(400, "bad_request", "This schedule runs once, on "+existing.s.When.On.String()+
				". A save may change when it runs, not whether it repeats: send when.on, or remove it and make a new one.")
		}
		if existing.s.When.TriggerOnly {
			return refusedSchedule(400, "bad_request", "This schedule has no time and runs only by hand or by webhook. "+
				"A save may give it a repeating time, not a date it runs once on: send at and days, or remove it and make a new one.")
		}
		return refusedSchedule(400, "bad_request", "This schedule repeats. A save may change when it runs, "+
			"not whether it repeats: send when.days, or remove it and make a new one.")
	}
	now := b.now()
	// A one-shot that already ran and is given a new date runs again on it:
	// `fired_at` is left behind with the old date, so the clock sees an
	// occurrence nobody has run yet.
	if moves {
		obj["when_changed_at"] = now.Unix()
	} else {
		if !existing.s.WhenChangedAt.IsZero() {
			obj["when_changed_at"] = existing.s.WhenChangedAt.Unix()
		}
		if !existing.s.FiredAt.IsZero() {
			obj["fired_at"] = existing.s.FiredAt.Unix()
		}
	}
	if !b.takeWriteRate() {
		return rateLimited()
	}
	raw, err := encodeFile(obj)
	if err != nil {
		return refusedSchedule(500, "write_failed", "The schedule file could not be written.")
	}
	ok, err = b.Store.SaveScheduleFile(ctx, existing.f, raw, cloudClock)
	if err != nil {
		b.audit("orchestrator.schedule.updated", map[string]string{"schedule": id, "ok": "0", "why": "write_failed"})
		return refusedSchedule(500, "write_failed", "The schedule file could not be written.")
	}
	if !ok {
		return refusedSchedule(409, "stale_write", "The schedule changed while it was being saved. Reload it before saving again.")
	}
	saved, ok := b.readBack(ctx, id)
	if !ok {
		written := schedule.FileRecord{ID: id, Body: raw, CloudClock: cloudClock}
		_, _ = b.Store.SaveScheduleFile(ctx, written, existing.f.Body, existing.f.CloudClock)
		b.audit("orchestrator.schedule.updated", map[string]string{"schedule": id, "ok": "0", "why": "unreadable"})
		return refusedSchedule(500, "write_failed",
			"The change was written and could not be read back, so the schedule you already had has been put back.")
	}
	b.audit("orchestrator.schedule.updated",
		authority.audit(permissionAudit(map[string]string{"schedule": id, "ok": "1"}, obj, carried)))
	return answered(map[string]any{"ok": true, "schedule": b.summary(saved, now)})
}
