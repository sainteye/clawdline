package orchestrator

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/task"
)

// Progress records one material boundary change.
func (b *Broker) Progress(ctx context.Context, id, secret, note string) (brokerstate.Record, error) {
	if _, _, err := b.Authenticate(ctx, id, secret); err != nil {
		return brokerstate.Record{}, err
	}
	trimmed := strings.TrimSpace(note)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > brokerstate.ProgressLimit {
		return brokerstate.Record{}, brokerstate.Refuse(http.StatusBadRequest, "bad_request",
			"note must be a non-empty sentence of at most "+strconv.Itoa(brokerstate.ProgressLimit)+" characters.")
	}
	var (
		stored ledger.BrokerNote
		added  bool
	)
	at := b.Now()
	record, _, err := b.MutateTx(ctx, id, "task.briefed", func(tx ports.BrokerTaskTx, r *brokerstate.Record) ([]ledger.Effect, error) {
		if r.State.Terminal() {
			return nil, brokerstate.Refuse(http.StatusConflict, "not_live",
				"This task is over; what it did belongs in its summary.")
		}
		// A repeated sentence is accepted and ignored rather than refused: a
		// child retrying a note it is unsure landed has done nothing wrong, and
		// the same sentence twice on a person's screen is noise. The note and
		// what it proves are one transaction.
		var err error
		if stored, added, err = tx.AppendNote(id, trimmed, at); err != nil {
			return nil, err
		}
		// A note proves the child read its briefing, which is the one thing a
		// spawn cannot prove by itself: bytes reaching a tty are not evidence
		// anybody read them, and an authenticated sentence is.
		if r.State != brokerstate.StateSpawning && r.State != brokerstate.StateQueued {
			// The record stays as it is; the note, if new, still commits.
			return nil, brokerstate.ErrUnchanged
		}
		r.State = brokerstate.StateBriefed
		return nil, nil
	})
	if err == nil && added {
		// After the note is durable, never before: a stream that shows a note
		// the store does not hold is a stream a reconnect contradicts.
		b.Outbox.PublishProgress(stored)
	}
	return record, err
}

// Notes reads what a task has said.
func (b *Broker) Notes(ctx context.Context, id string) ([]ledger.BrokerNote, error) {
	return b.Store.BrokerNotes(ctx, id, brokerstate.ProgressKept)
}

// Accept is the child signing for its briefing (docs/design-decisions.md D10).
//
// It is the first rung of the receipt chain — accepted, executed, delivered,
// observed, acknowledged — and until it existed that rung was empty. What
// stood in for it was weaker on both sides: bytes reaching a tty prove
// nothing was read (the shell once answered a briefing with
// `command not found: Your`), and a tab that starts a turn proves only that
// something is running — it may be a dialog, or a child that was already busy.
// Both of those are kept as evidence of **life** (observe.go), and neither
// moves a task to `briefed` any more. A progress note still does: it is signed
// with the same secret, so it says the same thing and more.
//
// Idempotent. A child retrying a receipt it is unsure landed has done nothing
// wrong, and the second one changes nothing.
func (b *Broker) Accept(ctx context.Context, id, secret string) (brokerstate.Record, error) {
	if _, _, err := b.Authenticate(ctx, id, secret); err != nil {
		return brokerstate.Record{}, err
	}
	now := b.Now()
	return b.Mutate(ctx, id, "task.accepted", func(r *brokerstate.Record) error {
		if r.State.Terminal() {
			return brokerstate.Refuse(http.StatusConflict, "not_live",
				"This task is over; a receipt for its briefing changes nothing now.")
		}
		changed := false
		if r.AcceptedAt.IsZero() {
			r.AcceptedAt = now
			changed = true
		}
		if r.State == brokerstate.StateSpawning || r.State == brokerstate.StateQueued {
			r.State = brokerstate.StateBriefed
			changed = true
		}
		if !changed {
			return brokerstate.ErrUnchanged
		}
		return nil
	})
}

// Complete is the child asking for its result to be collected now.
//
// It carries nothing and settles nothing by itself (D15). `result.json` is the
// one completion signal: the first version of this route took `status` and
// `summary` from the request body and settled on them, and because it usually
// arrived before the beat's five-second look at the file, the beat then found
// the task finished and skipped it — so the child's `symbols`, `artifacts`,
// `verification` and a review node's typed verdict never reached the record.
// Now this does exactly what the beat would do a few seconds later, and says
// plainly when there is nothing to collect.
func (b *Broker) Complete(ctx context.Context, id, secret string) error {
	return b.complete(ctx, id, secret, 0)
}

func (b *Broker) CompleteReport(ctx context.Context, id, secret string, round int) error {
	if round < 1 || round > pa.MaxWorkContinuations+1 {
		return brokerstate.Refuse(http.StatusBadRequest, "work_report_round", "The report round is outside the allowed range. / 回報輪次超出允許範圍。")
	}
	return b.complete(ctx, id, secret, round)
}

func (b *Broker) complete(ctx context.Context, id, secret string, round int) error {
	r, _, err := b.Authenticate(ctx, id, secret)
	if err != nil {
		return err
	}
	if round > 0 {
		if r.AssistantReview == nil {
			return brokerstate.Refuse(http.StatusConflict, "work_continuation_disabled", "This task does not accept round reports. / 此任務不接受逐輪回報。")
		}
		if r.Result != nil && r.Result.ReportRound >= round {
			return nil
		}
		if r.State.Terminal() && r.CanAmendWorkClose() {
			return b.collectCloseAmendment(ctx, r, round)
		}
		if r.ExpectedReportRound() != round {
			return brokerstate.Refuse(http.StatusConflict, "work_report_round", "The given round is not active. / 指定輪次目前不在執行中。")
		}
	}
	if r.State.Terminal() {
		return brokerstate.Refuse(http.StatusConflict, "already_done", "That task already finished.")
	}
	if r.AwaitingDispatcher() && r.AssistantReview.Pending == "" {
		return nil
	}
	settled, err := b.Collect(ctx, r)
	switch {
	case round > 0 && errors.Is(err, brokerstate.ErrAlreadyTerminal):
		current, _, readErr := b.Record(ctx, id)
		if readErr != nil {
			return readErr
		}
		if current.Result != nil && current.Result.ReportRound >= round {
			return nil
		}
		return brokerstate.Refuse(http.StatusConflict, "already_done", "The task ended before this report was collected. / 任務已在收取本次回報前結束。")
	case settled, errors.Is(err, brokerstate.ErrAlreadyTerminal):
		// The beat may have collected the same file a moment ago; either way
		// the file this caller wrote is what the record now says.
		return nil
	case errors.Is(err, task.ErrNoResult):
		if round > 0 {
			return brokerstate.Refuse(http.StatusConflict, "work_report_missing", "No report for this active round was collected. / 未收取本輪回報。")
		}
		return brokerstate.Refuse(http.StatusConflict, "result_not_written",
			"There is no result.json to collect. It is the completion signal: validate it and rename it "+
				"into place first; this route only asks for it to be collected now rather than on the next beat.")
	case errors.Is(err, beatsvc.ErrResultNotAuthentic):
		if round > 0 {
			return brokerstate.Refuse(http.StatusConflict, "result_rejected", "The report does not match the task, credential or round. / 回報與任務、憑證或輪次不符。")
		}
		return brokerstate.Refuse(http.StatusConflict, "result_rejected",
			"result.json is there but is not this task's: its protocol, task_id, status or task_secret "+
				"does not match. Nothing was settled.")
	case errors.Is(err, beatsvc.ErrResultUnreadable):
		if round > 0 {
			return brokerstate.Refuse(http.StatusConflict, "result_unreadable", "The round report could not be read. / 無法讀取此輪回報。")
		}
		return brokerstate.Refuse(http.StatusConflict, "result_unreadable",
			"result.json is there but is not readable JSON. Nothing was settled.")
	}
	return err
}

// Acknowledge stops the completion notice.
//
// It is the last rung of the receipt chain the whole product is built on:
// accepted, executed, delivered, observed, acknowledged. A transport success
// proves the fourth at best, so this is the only thing that ends the resend.
func (b *Broker) Acknowledge(ctx context.Context, id, noticeID string) (changed bool, err error) {
	if _, _, err := b.Record(ctx, id); err != nil {
		if ref, ok := err.(brokerstate.Refusal); ok && ref.Code == "orchestrator_store_unavailable" {
			return false, err
		}
		if brokerstate.IsUnreadable(err) {
			return false, err
		}
		// The one route whose 404 names the id, as the Swift app's does.
		return false, brokerstate.RefuseRaw(http.StatusNotFound, "not_found", "No task named "+id+".")
	}
	// A compare-and-set against the transition this read saw, retried a few
	// times because the pump may move the notice between the read and the
	// write — and an ACK must not be lost to a race it would win on the next
	// read. Whatever the pump learned in the meantime, the ACK is what ends
	// the sequence.
	for tries := 0; tries < 4; tries++ {
		r, _, err := b.Record(ctx, id)
		if err != nil {
			return false, err
		}
		if r.Notice == nil {
			return false, brokerstate.Refuse(http.StatusConflict, "completion_not_reconciled",
				"This terminal task has no durable completion envelope; reconcile it or poll result.json.")
		}
		if !constantEqual(r.Notice.ID, strings.ToLower(noticeID)) {
			return false, brokerstate.Refuse(http.StatusConflict, "completion_notice_mismatch",
				"The notice id does not identify this task's completion envelope.")
		}
		if r.Notice.State == brokerstate.NoticeAcknowledged {
			return false, nil
		}
		now := b.Now()
		if b.MoveNotice(ctx, id, *r.Notice, "task.completion.acknowledged", func(n *brokerstate.Notice) {
			if n.ObservedAt.IsZero() {
				n.ObservedAt = now
			}
			n.AcknowledgedAt = now
			n.State = brokerstate.NoticeAcknowledged
			n.NextRetryAt = beatsvc.ZeroTime
			n.LastError = nil
		}) {
			b.Outbox.ForgetNotice(r.Notice.ID)
			return true, nil
		}
	}
	return false, brokerstate.Refuse(http.StatusInternalServerError, "completion_store_failed",
		"The acknowledgement could not be persisted; retry it.")
}

// Land settles the obligation a delivery leaves behind.
//
// `landed` is proved, never asserted, and what it proves is that **this
// task's** work reached the target (D17, landing.go) — not merely that some
// commit is on it, which the task's own base always is.
//
// A settled landing can be corrected and cannot be overwritten in silence
// (D18). A resend that says what the record says is a replay: nothing is
// written, nothing is re-proved, and the answer is the record. A resend that
// differs is a write, and a write has two honest answers — applied or refused
// — so it passes the gate the first one passed, and what it replaced is kept
// as `corrected_from` and in a `landing.corrected` event. The Swift app once
// answered `ok` to a correction it had not applied, and a record on that
// machine came to name another task's commit for good.
func (b *Broker) Land(ctx context.Context, id string, req brokerstate.LandingRequest) (brokerstate.Record, error) {
	record, err := b.ApplyLanding(ctx, id, req)
	// A landing the root recorded is the root saying it read the delivery, and
	// a better receipt than the ACK it was asked for (NoticeSeen). Written here
	// rather than inside land() so every way of getting to a landing — the
	// first one, a replay of it, a correction — closes the notice the same way;
	// the credential is the rule, because a landing written with the task
	// secret is the child's own voice.
	if err == nil && req.Machine {
		b.NoticeSeen(ctx, id, beatsvc.SeenByLanding)
	}
	return record, err
}

// NotifyResult is what a push answered.
type NotifyResult struct {
	Sent   int
	Failed int
}

// AgentNotify wakes the person, at most five times per task.
//
// Every gate here is a refusal a child must be able to tell apart: a disabled
// setting is not its fault, an exhausted allowance is not a fault at all, and
// a machine with nothing subscribed is a fact about the machine. None of them
// is a reason to retry, and the briefing says so.
func (b *Broker) AgentNotify(ctx context.Context, id, secret, title, body string) (NotifyResult, error) {
	r, _, err := b.Authenticate(ctx, id, secret)
	if err != nil {
		return NotifyResult{}, err
	}
	if err := b.notifyAllowed(); err != nil {
		return NotifyResult{}, err
	}
	if r.State.Terminal() {
		if r.FinishedAt.IsZero() || b.Now().Sub(r.FinishedAt) > brokerstate.NotifyGrace {
			return NotifyResult{}, brokerstate.Refuse(http.StatusConflict, "notify_expired",
				"That task's notification window has expired.")
		}
	}
	if err := notifyFields(title, body); err != nil {
		return NotifyResult{}, err
	}
	if !b.CanPush() {
		return NotifyResult{}, brokerstate.Refuse(http.StatusConflict, "not_subscribed",
			"No device has asked for notifications yet.")
	}
	outbox := b.Store
	if outbox == nil {
		return NotifyResult{}, brokerstate.StoreError(brokerstate.ErrOutboxStoreUnavailable)
	}
	perTask, perHour, err := outbox.NotificationCounts(ctx, id)
	if err != nil {
		return NotifyResult{}, err
	}
	if perTask >= brokerstate.NotifyTaskLimit {
		return NotifyResult{}, brokerstate.Refuse(http.StatusTooManyRequests, "notify_limit",
			"That task has sent its five notifications.")
	}
	if perHour >= brokerstate.NotifyHourLimit {
		return NotifyResult{}, brokerstate.Refuse(http.StatusTooManyRequests, "rate_limited",
			"Too many agent notifications; wait for the hourly window.")
	}
	label := r.Title
	if label == "" && r.Root != nil {
		label = r.Root.Label
	}
	// Tapping it opens the root the task reports to, when that root is a
	// session this machine is watching (D24).
	return b.sendNotify(ctx, id, label+": "+title, title, body, r.RootTerminalID, "agent-task-"+id, brokerstate.PushDestination{})
}

// MachineNotify is POST /v1/orchestrator/notify: a root — which holds this
// machine's orchestrator token and no task secret — pushing one sentence to the
// person (the Swift app's `Orchestrator.agentNotify(title:body:sessionID:)`).
//
// It has no per-task allowance because there is no task; it spends the same
// hourly one a child's notification does, because the person being woken is
// the same person. Its row in the notification ledger names no task. session
// only chooses where tapping it lands, and only when it names a session this
// machine is watching: the token proves this machine's person asked, never which
// session did.
func (b *Broker) MachineNotify(ctx context.Context, title, body, session string) (NotifyResult, error) {
	return b.machineNotify(ctx, title, body, session, brokerstate.PushDestination{})
}

func (b *Broker) machineNotify(ctx context.Context, title, body, session string, dest brokerstate.PushDestination) (NotifyResult, error) {
	if err := b.notifyAllowed(); err != nil {
		return NotifyResult{}, err
	}
	if err := notifyFields(title, body); err != nil {
		return NotifyResult{}, err
	}
	if !b.CanPush() {
		return NotifyResult{}, brokerstate.Refuse(http.StatusConflict, "not_subscribed",
			"No device has asked for notifications yet.")
	}
	outbox := b.Store
	if outbox == nil {
		return NotifyResult{}, brokerstate.StoreError(brokerstate.ErrOutboxStoreUnavailable)
	}
	_, perHour, err := outbox.NotificationCounts(ctx, machineNotifyTask)
	if err != nil {
		return NotifyResult{}, err
	}
	if perHour >= brokerstate.NotifyHourLimit {
		return NotifyResult{}, brokerstate.Refuse(http.StatusTooManyRequests, "rate_limited",
			"Too many agent notifications; wait for the hourly window.")
	}
	return b.sendNotify(ctx, machineNotifyTask, "Clawdline: "+title, title, body, session, "agent-root", dest)
}

// MachineNotifyBot spends exactly the same switch, hourly allowance and ledger
// as other agent notices, while keeping its tap out of terminal Sessions.
func (b *Broker) MachineNotifyBot(ctx context.Context, title, body, bot, conversation string) (NotifyResult, error) {
	if bot == "" || conversation == "" {
		return NotifyResult{}, brokerstate.Refuse(http.StatusBadRequest, "bad_request", "A Bot destination needs its current conversation.")
	}
	return b.machineNotify(ctx, title, body, "", brokerstate.PushDestination{Bot: bot, Conversation: conversation})
}

// machineNotifyTask is the task id a root's own notification is recorded
// under: none. No task id is empty, so it cannot be mistaken for one.
const machineNotifyTask = ""

// notifyAllowed is the person's `orchestrator_agent_notify` setting, asked of
// both routes before anything else about the request is judged.
func (b *Broker) notifyAllowed() error {
	if !b.NotifyEnabled() {
		return brokerstate.Refuse(http.StatusConflict, "agent_notify_disabled",
			"Agent notifications were turned off by the user. Turn them on in Notifications.")
	}
	return nil
}

// notifyFields is the two bounds every agent notification is held to.
func notifyFields(title, body string) error {
	if strings.TrimSpace(title) == "" || utf8.RuneCountInString(title) > brokerstate.NotifyTitleLimit {
		return brokerstate.Refuse(http.StatusBadRequest, "bad_request",
			"title must be non-empty and at most 80 characters.")
	}
	if strings.TrimSpace(body) == "" || utf8.RuneCountInString(body) > brokerstate.NotifyBodyLimit {
		return brokerstate.Refuse(http.StatusBadRequest, "bad_request",
			"body must be non-empty and at most 500 characters.")
	}
	return nil
}

// sendNotify pushes one notification and records it once a device took it.
// A push nobody could receive is not recorded, so it spends no allowance.
func (b *Broker) sendNotify(ctx context.Context, task, displayed, title, body, terminal, tag string, dest brokerstate.PushDestination) (NotifyResult, error) {
	if err := brokerstate.Outside(); err != nil {
		return NotifyResult{}, err
	}
	sent, failed, err := b.SendPush(ctx, displayed, body, terminal, tag, dest)
	if err != nil {
		return NotifyResult{}, brokerstate.Refuse(http.StatusBadGateway, "push_failed",
			"One or more push services did not accept the notification.")
	}
	if sent == 0 && failed == 0 {
		return NotifyResult{}, brokerstate.Refuse(http.StatusConflict, "not_subscribed",
			"No device has asked for notifications yet.")
	}
	outbox := b.Store
	if outbox == nil {
		return NotifyResult{}, brokerstate.StoreError(brokerstate.ErrOutboxStoreUnavailable)
	}
	if _, _, err := outbox.RecordNotification(ctx, task, title, body); err != nil {
		return NotifyResult{}, err
	}
	if failed > 0 {
		return NotifyResult{Sent: sent, Failed: failed}, brokerstate.RefuseWith(http.StatusBadGateway, "push_failed",
			"One or more push services did not accept the notification.",
			map[string]any{"sent": sent, "failed": failed})
	}
	return NotifyResult{Sent: sent, Failed: failed}, nil
}

// Inflight is every line of work outstanding in one repository.
//
// A task never sees itself in its own answer: it asked what else is going on,
// and a row naming the asker is the one row it cannot act on.
func (b *Broker) Inflight(ctx context.Context, repo, exclude string) ([]beatsvc.InventoryRow, error) {
	rows, err := b.RowsMatching(ctx, repo, func(r brokerstate.Record) bool {
		if r.ID == exclude {
			return false
		}
		if !r.State.Terminal() {
			return true
		}
		// Terminal tasks without a worktree are always settled. A settled
		// landing may still offer cleanup in inventory, but never outstanding work.
		if r.Worktree == nil {
			return false
		}
		return r.Landing == nil || !beatsvc.SettledLanding(r.Landing.State)
	})
	if err != nil {
		return nil, err
	}
	out := []beatsvc.InventoryRow{}
	for _, row := range rows {
		if row.Task == exclude {
			continue
		}
		switch row.Section {
		case beatsvc.VisibilityLive, beatsvc.VisibilityUnreadable:
			out = append(out, row)
		case beatsvc.VisibilityUnlanded:
			row.Section = beatsvc.VisibilityUnmerged
			out = append(out, row)
		}
	}
	return out, nil
}

// ReadInflight resolves a project before projecting its outstanding work.
// It does not build disposal advice or an unused full-inventory receipt.
func (b *Broker) ReadInflight(ctx context.Context, project string) (string, []beatsvc.InventoryRow, error) {
	repo, err := b.RepositoryOf(ctx, project)
	if err != nil {
		return "", nil, err
	}
	rows, err := b.Inflight(ctx, repo, "")
	return repo, rows, err
}

// InflightFor is the per-task form: the repository comes from the task, so a
// child cannot ask about a repository it was not sent to.
func (b *Broker) InflightFor(ctx context.Context, id, secret string) (string, []beatsvc.InventoryRow, error) {
	r, _, err := b.Authenticate(ctx, id, secret)
	if err != nil {
		return "", nil, err
	}
	repo := r.Repository
	if repo == "" {
		resolved, err := b.Resources.Git.Toplevel(ctx, r.ProjectDir)
		if err != nil {
			return "", nil, brokerstate.Refuse(http.StatusConflict, "not_a_repository",
				"This task's directory is not inside a Git repository.")
		}
		repo = resolved
	}
	rows, err := b.Inflight(ctx, repo, id)
	return repo, rows, err
}

func constantEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}
