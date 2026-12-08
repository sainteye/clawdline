package schedules

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/schedule"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
)

// Run is `runSchedule`: now, ignoring `enabled` and the clock, and refusing
// while a run from this schedule is still working. How many times it has run
// already is never a reason: a one-shot that ran may be pressed again.
//
// A trigger-only schedule is the exception to ignoring `enabled`: it has no
// clock, so a press is not a check of what the clock will do but the thing
// itself, and a disabled one refuses it exactly as its webhook does.
func (b *ScheduleBook) Run(ctx context.Context, id string) ScheduleReply {
	return b.run(ctx, id, false)
}

// RunForced is the person's explicit override after Run answered
// schedule_active. It leaves the earlier task running and tries to dispatch a
// second one; broker capacity and claims arbitration still decide whether that
// second task is safe to start.
func (b *ScheduleBook) RunForced(ctx context.Context, id string) ScheduleReply {
	return b.run(ctx, id, true)
}

func (b *ScheduleBook) run(ctx context.Context, id string, force bool) ScheduleReply {
	if !b.dispatchEnabled() {
		return refusedSchedule(403, "orchestrator_disabled", "Task dispatch is switched off in Settings.")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	h, ok, err := b.named(ctx, id)
	if err != nil {
		// Not knowing is not "there is none": a 404 here would be filed against
		// the caller's key for ten minutes.
		return refusedSchedule(500, "store_unreadable", "The schedule could not be read.")
	}
	if !ok {
		return refusedSchedule(404, "not_found", "No schedule named that")
	}
	// A press is never refused for how many times the schedule has run:
	// `fired_at` only keeps the clock from running a one-shot's date twice.
	if h.s.When.TriggerOnly && !h.s.Enabled {
		return refusedSchedule(409, "schedule_disabled", "This schedule is disabled.")
	}
	runs, err := b.Store.ScheduleRuns(ctx, id)
	if err != nil {
		return refusedSchedule(500, "store_unreadable", "The schedule's runs could not be read.")
	}
	// No settling here: whether a run is finished is the broker's answer,
	// kept current by its own beat — the result collected, the timeout run —
	// and read straight off its row.
	for _, r := range runs {
		// A run whose task record is gone cannot be working; one still queued,
		// spawning or briefed is.
		if !force && r.State != "" && !finished(r.State) {
			return refusedSchedule(409, "schedule_active", "The previous task from this schedule is still active.")
		}
	}
	audit := map[string]string{"schedule": id, "how": "manual"}
	if force {
		audit["force"] = "1"
	}
	b.audit("orchestrator.schedule.run", audit)
	// A run at or after an occurrence stands for it, so that occurrence is
	// claimed before the dispatch — the timer must not open a second session for
	// it if this process dies half way. A validation press before the scheduled
	// time consumes nothing, and so does not spend a one-shot. A refused run
	// hands the occurrence back, as the Swift app records it only on success.
	consumed := h.s.When.LatestFire(b.now(), b.scheduleLoc(h.s))
	claimed := false
	if !consumed.IsZero() {
		claimed, _ = b.Store.ClaimScheduleFire(ctx, id, consumed)
	}
	taskID, dir, replayed, warning, err := b.dispatch(ctx, h.s, consumed, "manual")
	if err != nil {
		if claimed {
			_ = b.Store.RestoreScheduleFire(ctx, id, consumed, h.f.LastFire)
		}
		var refusal model.Refusal
		if errors.As(err, &refusal) {
			status := refusal.Status
			if status == 0 {
				status = 500
			}
			r := refusedSchedule(status, refusal.Code, refusal.Message)
			r.RawMessage = refusal.RawMessage
			r.Extra = refusal.Extra
			return r
		}
		return refusedScheduleRaw(500, "dispatch_failed", err.Error())
	}
	if !consumed.IsZero() && h.s.When.Once() {
		b.markFired(ctx, id, consumed)
	}
	body := map[string]any{"ok": true, "task_id": taskID, "task_dir": dir, "replayed": replayed}
	if warning != "" {
		body["warnings"] = []string{warning}
	}
	return answered(body)
}

// RunWebhook admits a Cloud delivery with the task id already durably chosen
// by the delivery journal. Unlike a manual validation press, a webhook honors
// enabled: it is unattended execution and must not revive a paused schedule.
func (b *ScheduleBook) RunWebhook(ctx context.Context, id, taskID string) ScheduleReply {
	return b.runWebhook(ctx, id, taskID, nil, nil)
}

func (b *ScheduleBook) InvestigationBound(ctx context.Context, id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	h, ok, err := b.named(ctx, id)
	if err != nil {
		return err
	}
	if !ok || !h.s.When.TriggerOnly || h.s.TaskString("kind") != schedulewebhook.InvestigationKind {
		return schedulewebhook.ErrInvestigationInvalid
	}
	return nil
}

func (b *ScheduleBook) RunInvestigationWebhook(ctx context.Context, id, taskID string, ref schedulewebhook.InvestigationRef, evidence []byte) ScheduleReply {
	return b.runWebhook(ctx, id, taskID, &ref, evidence)
}

func (b *ScheduleBook) runWebhook(ctx context.Context, id, taskID string, investigation *schedulewebhook.InvestigationRef, evidence []byte) ScheduleReply {
	if !b.dispatchEnabled() {
		return refusedSchedule(403, "orchestrator_disabled", "Task dispatch is switched off in Settings.")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	h, ok, err := b.named(ctx, id)
	if err != nil {
		return refusedSchedule(500, "binding_store_unavailable", "The schedule could not be read.")
	}
	if !ok {
		return refusedSchedule(404, "schedule_not_found", "No schedule named that")
	}
	runs, err := b.Store.ScheduleRuns(ctx, id)
	if err != nil {
		return refusedSchedule(500, "binding_store_unavailable", "The schedule's runs could not be read.")
	}
	replay := false
	recordedReplay := false
	for _, run := range runs {
		if run.TaskID == taskID {
			// The broker is idempotent by task id. Let it replay the exact
			// dispatch so a crash after admission advances the receipt journal.
			replay = true
			recordedReplay = run.State != ""
			continue
		}
		if run.State != "" && !finished(run.State) {
			return refusedSchedule(409, "schedule_active", "The previous task from this schedule is still active.")
		}
	}
	if !replay && !h.s.Enabled {
		return refusedSchedule(409, "schedule_disabled", "This schedule is disabled.")
	}
	if !recordedReplay && ((investigation == nil && h.s.TaskString("kind") == schedulewebhook.InvestigationKind) || (investigation != nil && (!h.s.When.TriggerOnly || h.s.TaskString("kind") != schedulewebhook.InvestigationKind))) {
		return refusedSchedule(409, "schedule_invalid", "The schedule is not investigation-bound.")
	}
	b.audit("orchestrator.schedule.run", map[string]string{"schedule": id, "how": "webhook"})
	id, dir, replayed, warning, err := b.dispatchInvestigationID(ctx, h.s, time.Time{}, "webhook", taskID, investigation, evidence)
	if err != nil {
		var refusal model.Refusal
		if errors.As(err, &refusal) {
			status := refusal.Status
			if status == 0 {
				status = 500
			}
			r := refusedSchedule(status, refusal.Code, refusal.Message)
			r.RawMessage = refusal.RawMessage
			r.Extra = refusal.Extra
			return r
		}
		return refusedScheduleRaw(500, "dispatch_failed", err.Error())
	}
	if h.s.When.Once() {
		b.markFired(ctx, h.s.ID, b.now())
	}
	body := map[string]any{"ok": true, "task_id": id, "task_dir": dir, "replayed": replayed}
	if warning != "" {
		body["warnings"] = []string{warning}
	}
	return answered(body)
}

// WebhookTaskState reads the broker-backed state of one webhook run.
func (b *ScheduleBook) WebhookTaskState(ctx context.Context, scheduleID, taskID string) (string, error) {
	runs, err := b.Store.ScheduleRuns(ctx, scheduleID)
	if err != nil {
		return "", err
	}
	for _, run := range runs {
		if run.TaskID == taskID {
			return run.State, nil
		}
	}
	return "", nil
}

// dispatch hands one occurrence to the broker, which runs it as a task like
// any other: the same claims arbitration, record, briefing, secret, timeout
// and result collection (D07). No rule is repeated here.
//
// The run is linked to the schedule before the broker records the task, so a
// process that dies between the two still leaves the schedule knowing it made
// that task. The link is taken back only on the broker's answer that it
// recorded nothing; a broker that could not say leaves the link, which names a
// task that either exists or reads as "record gone" — never as working.
//
// A tab that never opened is the broker's `spawn_failed`, already terminal
// and so not holding back the next occurrence; it is a run that could not
// start, and is answered as a refusal. A tab that opened and could not be
// given its first message is a run, answered with a warning: the broker's
// beat decides what became of it, and its timeout ends it either way.
func (b *ScheduleBook) dispatch(ctx context.Context, s schedule.Schedule, fire time.Time, how string) (string, string, bool, string, error) {
	return b.dispatchID(ctx, s, fire, how, newUUID())
}

func (b *ScheduleBook) dispatchID(ctx context.Context, s schedule.Schedule, fire time.Time, how, id string) (string, string, bool, string, error) {
	return b.dispatchInvestigationID(ctx, s, fire, how, id, nil, nil)
}

func (b *ScheduleBook) dispatchInvestigationID(ctx context.Context, s schedule.Schedule, fire time.Time, how, id string, investigation *schedulewebhook.InvestigationRef, evidence []byte) (string, string, bool, string, error) {
	if b.Broker == nil {
		return id, "", false, "", errors.New("this daemon has no broker to run a schedule through")
	}
	if err := b.Store.RecordScheduleRun(ctx, id, s.ID, b.now(), fire, how); err != nil {
		return "", "", false, "", fmt.Errorf("the run could not be recorded: %w", err)
	}
	// The broker waits for the child's composer before it types, and a tab
	// that opens slowly is not this pass's fault; three minutes, as a
	// dispatch route gives it, and never the caller's own deadline.
	opening, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	defer cancel()
	out, err := b.Broker.DispatchScheduled(opening, dispatchsvc.ScheduledRun{
		TaskID: id, ScheduleID: s.ID, Title: s.Title, Template: s.Task, CloseTab: string(s.CloseTab),
		ArchiveConversation: s.ArchiveCodexConversation && s.TaskString("assistant") == "codex",
		Investigation:       investigation, InvestigationBundle: evidence,
	})
	if out.Absent {
		_ = b.Store.ForgetScheduleRun(ctx, id)
	}
	if err != nil && !out.Absent {
		return id, "", false, "", model.Refusal{Status: 503, Code: "outcome_unknown", Message: "The broker could not confirm the scheduled dispatch."}
	}
	if err != nil {
		return id, "", false, "", err
	}
	record := out.Record
	if record.State == model.StateSpawnFailed {
		why := record.SpawnError
		if why == "" {
			why = record.Verdict
		}
		return id, record.Dir, out.Replayed, "", model.Refusal{
			Status: 500, Code: "spawn_failed", Message: "The session did not open: " + why,
		}
	}
	warning := ""
	if record.SpawnError != "" {
		warning = "The session opened, and its first message could not be typed into it: " + record.SpawnError
		log.Printf("schedule %s: task %s: %s", s.ID, id, warning)
	}
	payload, _ := json.Marshal(map[string]any{"schedule": s.ID, "how": how, "fire": unixOrZero(fire), "warning": warning})
	_ = b.Store.AppendScheduleFired(ctx, id, payload)
	return id, record.Dir, out.Replayed, warning, nil
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// markFired is `markScheduleFired`: `fired_at` onto a one-shot's own file, so
// its retirement outlives this process. Everything else is carried untouched.
func (b *ScheduleBook) markFired(ctx context.Context, id string, fired time.Time) {
	f, ok, err := b.Store.ScheduleFileByID(ctx, id)
	if err != nil || !ok {
		return
	}
	obj, err := schedule.Decode(f.Body)
	if err != nil {
		return
	}
	if _, stamped := obj["fired_at"]; stamped {
		return
	}
	// Only onto the file that still names this occurrence: a save that moved
	// the date while the session was opening has made a new occurrence, and
	// stamping it would spend a run that has not happened.
	current, err := schedule.Parse(obj, id, b.isDirectory)
	if err != nil || !current.When.Once() || current.Stale(fired) ||
		!current.When.LatestFire(fired, b.scheduleLoc(current)).Equal(fired) {
		b.audit("orchestrator.schedule.spent", map[string]string{"schedule": id, "ok": "0", "why": "retimed"})
		return
	}
	obj["fired_at"] = fired.Unix()
	raw, err := encodeFile(obj)
	if err == nil {
		_, err = b.Store.ReplaceScheduleFile(ctx, id, raw)
	}
	ok = err == nil
	b.audit("orchestrator.schedule.spent", map[string]string{"schedule": id, "ok": boolText(ok)})
}

func boolText(ok bool) string {
	if ok {
		return "1"
	}
	return "0"
}

// Export is every stored schedule file, byte for byte, by the name the Swift
// app would give it.
func (b *ScheduleBook) Export(ctx context.Context) (map[string]string, error) {
	files, err := b.Store.ScheduleFiles(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range files {
		out[f.ID+".json"] = string(f.Body)
	}
	return out, nil
}

// BindWebhook is `ScheduleWebhookBindingCoordinator.bind`: the local mapping
// from an opaque Cloud hook to a schedule, made durable before the Cloud is
// asked to activate the hook, so a lost answer is repaired by replaying the
// same request id. It never accepts a trigger token.
//
// hookRevision is the revision the hook is at, which a move raises; nil is a
// new hook, at 0. It enters the request's digest only when given, so a
// request recorded before the field existed still replays as itself.
func (b *ScheduleBook) BindWebhook(ctx context.Context, requestID, hookID, scheduleID string,
	replaceHookID *string, hookRevision *int64, sender string) (int, []byte) {
	replace := any(nil)
	if replaceHookID != nil {
		replace = *replaceHookID
	}
	fields := map[string]any{"hook_id": hookID, "replace_hook_id": replace, "schedule_id": scheduleID}
	expected := int64(0)
	if hookRevision != nil {
		fields["hook_revision"] = *hookRevision
		expected = *hookRevision
	}
	canonical, _ := json.Marshal(fields)
	sum := sha256.Sum256(canonical)
	digest := hex.EncodeToString(sum[:])
	finish := func(status int, code string, body []byte) (int, []byte) {
		b.audit("schedule_webhook.bind", map[string]string{"request": trim(requestID, 64),
			"sender": trim(sender, 64), "status": fmt.Sprint(status), "result": orText(code, "accepted")})
		return status, body
	}
	failure := func(status int, code string) (int, string, []byte) {
		body, _ := json.Marshal(map[string]any{"error": map[string]any{"code": code, "message": code}})
		return status, code, body
	}
	if !schedule.ValidID(requestID) {
		return finish(failure(503, "binding_store_unavailable"))
	}
	begun, err := b.Store.BeginWebhookBind(ctx, requestID, digest, b.now())
	if err != nil {
		return finish(failure(503, "binding_store_unavailable"))
	}
	switch {
	case begun.Conflict:
		return finish(failure(409, "idempotency_conflict"))
	case !begun.Fresh && !begun.Pending:
		return finish(begun.Status, begun.Code, begun.Body)
	}
	complete := func(status int, code string, body []byte) (int, []byte) {
		if status < 500 {
			if err := b.Store.CompleteWebhookBind(ctx, requestID, digest, status, code, body, b.now()); err != nil {
				return finish(failure(503, "binding_store_unavailable"))
			}
		}
		return finish(status, code, body)
	}
	bound, ok, err := b.named(ctx, scheduleID)
	if err != nil {
		return complete(failure(503, "binding_store_unavailable"))
	} else if !ok {
		return complete(failure(404, "schedule_not_found"))
	}
	// The declaration covers this activation only. A schedule changed after it
	// is still refused before each run by InvestigationBound.
	investigation := bound.s.Enabled && bound.s.When.TriggerOnly &&
		bound.s.TaskString("kind") == schedulewebhook.InvestigationKind
	if !schedulewebhook.ValidHookID(hookID) || (replaceHookID != nil && !schedulewebhook.ValidHookID(*replaceHookID)) ||
		expected < 0 {
		return complete(failure(503, "binding_store_unavailable"))
	}
	replacing := ""
	if replaceHookID != nil {
		replacing = *replaceHookID
	}
	b.mu.Lock()
	err = b.Store.BindScheduleWebhook(ctx, hookID, scheduleID, replacing, b.now())
	b.mu.Unlock()
	if err != nil {
		if errors.Is(err, schedulewebhook.ErrBindingConflict) {
			return complete(failure(409, "binding_conflict"))
		}
		return complete(failure(503, "binding_store_unavailable"))
	}
	if b.Activate == nil {
		return complete(failure(401, "no_machine_credential"))
	}
	activate := b.Activate
	if investigation {
		if b.ActivateInvestigation == nil {
			return finish(failure(503, "cloud_upgrade_required"))
		}
		activate = b.ActivateInvestigation
	}
	revision, err := activate(ctx, hookID, requestID, expected)
	if err != nil {
		// A Cloud that does not know the purpose is not asked again without
		// it: the same key must keep its body, and an unmarked investigation
		// hook is the miss this declaration exists to prevent. Not recorded,
		// so the same request succeeds once Cloud is upgraded.
		if errors.Is(err, schedulewebhook.ErrCloudUpgradeRequired) {
			return finish(failure(503, "cloud_upgrade_required"))
		}
		// Cloud's own refusal is said as itself — `stale_revision` once hid
		// behind this 503 for every moved hook. What did not reach Cloud, or
		// came back unreadable, stays temporarily unavailable.
		var refusal schedulewebhook.CloudAPIError
		if errors.As(err, &refusal) && refusal.ErrorCode() != "" &&
			(refusal.HTTPStatus() == 404 || refusal.HTTPStatus() == 409) {
			return complete(failure(refusal.HTTPStatus(), refusal.ErrorCode()))
		}
		return complete(failure(503, "temporarily_unavailable"))
	}
	body, _ := json.Marshal(map[string]any{"accepted": true, "hook_id": hookID, "schedule_id": scheduleID,
		"binding_state": "active", "hook_revision": revision})
	return complete(200, "", body)
}

func trim(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func orText(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// newUUID is a random lower-case UUID: a schedule id, and a scheduled task's
// id, as the Swift app mints both.
func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("no randomness: " + err.Error())
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
