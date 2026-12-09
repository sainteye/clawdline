package orchestrator

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/task"
)

// Complete is the child asking for its result to be collected now.
func (b *Broker) Complete(ctx context.Context, id, secret string) error {
	return b.complete(ctx, id, secret, 0)
}

func (b *Broker) CompleteReport(ctx context.Context, id, secret string, round int) error {
	if round < 1 || round > pa.MaxWorkContinuations+1 {
		return model.Refuse(http.StatusBadRequest, "work_report_round", "The report round is outside the allowed range. / 回報輪次超出允許範圍。")
	}
	return b.complete(ctx, id, secret, round)
}

func (b *Broker) complete(ctx context.Context, id, secret string, round int) error {
	r, _, err := b.Ledger.Authenticate(ctx, id, secret)
	if err != nil {
		return err
	}
	if round > 0 {
		if r.AssistantReview == nil {
			return model.Refuse(http.StatusConflict, "work_continuation_disabled", "This task does not accept round reports. / 此任務不接受逐輪回報。")
		}
		if r.Result != nil && r.Result.ReportRound >= round {
			return nil
		}
		if r.State.Terminal() && r.CanAmendWorkClose() {
			return b.collectCloseAmendment(ctx, r, round)
		}
		if r.ExpectedReportRound() != round {
			return model.Refuse(http.StatusConflict, "work_report_round", "The given round is not active. / 指定輪次目前不在執行中。")
		}
	}
	if r.State.Terminal() {
		return model.Refuse(http.StatusConflict, "already_done", "That task already finished.")
	}
	if r.AwaitingDispatcher() && r.AssistantReview.Pending == "" {
		return nil
	}
	settled, err := b.Beat.Collect(ctx, r)
	switch {
	case round > 0 && errors.Is(err, brokerstate.ErrAlreadyTerminal):
		current, _, readErr := b.Ledger.Record(ctx, id)
		if readErr != nil {
			return readErr
		}
		if current.Result != nil && current.Result.ReportRound >= round {
			return nil
		}
		return model.Refuse(http.StatusConflict, "already_done", "The task ended before this report was collected. / 任務已在收取本次回報前結束。")
	case settled, errors.Is(err, brokerstate.ErrAlreadyTerminal):
		return nil
	case errors.Is(err, task.ErrNoResult):
		if round > 0 {
			return model.Refuse(http.StatusConflict, "work_report_missing", "No report for this active round was collected. / 未收取本輪回報。")
		}
		return model.Refuse(http.StatusConflict, "result_not_written",
			"There is no result.json to collect. It is the completion signal: validate it and rename it "+
				"into place first; this route only asks for it to be collected now rather than on the next beat.")
	case errors.Is(err, beatsvc.ErrResultNotAuthentic):
		if round > 0 {
			return model.Refuse(http.StatusConflict, "result_rejected", "The report does not match the task, credential or round. / 回報與任務、憑證或輪次不符。")
		}
		return model.Refuse(http.StatusConflict, "result_rejected",
			"result.json is there but is not this task's: its protocol, task_id, status or task_secret "+
				"does not match. Nothing was settled.")
	case errors.Is(err, beatsvc.ErrResultUnreadable):
		if round > 0 {
			return model.Refuse(http.StatusConflict, "result_unreadable", "The round report could not be read. / 無法讀取此輪回報。")
		}
		return model.Refuse(http.StatusConflict, "result_unreadable",
			"result.json is there but is not readable JSON. Nothing was settled.")
	}
	return err
}

// Land settles the obligation a delivery leaves behind.
func (b *Broker) Land(ctx context.Context, id string, req brokerstate.LandingRequest) (brokerstate.Record, error) {
	record, err := b.Maintenance.ApplyLanding(ctx, id, req)
	if err == nil && req.Machine {
		b.Beat.NoticeSeen(ctx, id, beatsvc.SeenByLanding)
	}
	return record, err
}

// NotifyResult is what a push answered.
type NotifyResult struct {
	Sent   int
	Failed int
}

// AgentNotify wakes the person, at most five times per task.
func (b *Broker) AgentNotify(ctx context.Context, id, secret, title, body string) (NotifyResult, error) {
	r, _, err := b.Ledger.Authenticate(ctx, id, secret)
	if err != nil {
		return NotifyResult{}, err
	}
	if err := notifyAllowed(b.Ledger.NotifyEnabled()); err != nil {
		return NotifyResult{}, err
	}
	if r.State.Terminal() {
		if r.FinishedAt.IsZero() || b.Ledger.Now().Sub(r.FinishedAt) > brokerstate.NotifyGrace {
			return NotifyResult{}, model.Refuse(http.StatusConflict, "notify_expired",
				"That task's notification window has expired.")
		}
	}
	if err := notifyFields(title, body); err != nil {
		return NotifyResult{}, err
	}
	if !b.Ledger.CanPush() {
		return NotifyResult{}, model.Refuse(http.StatusConflict, "not_subscribed",
			"No device has asked for notifications yet.")
	}
	if b.Ledger.Store == nil || b.Ledger.Store.Tasks == nil {
		return NotifyResult{}, model.StoreError(outboxsvc.ErrOutboxStoreUnavailable)
	}
	perTask, perHour, err := b.Ledger.Store.Tasks.NotificationCounts(ctx, id)
	if err != nil {
		return NotifyResult{}, err
	}
	if perTask >= brokerstate.NotifyTaskLimit {
		return NotifyResult{}, model.Refuse(http.StatusTooManyRequests, "notify_limit",
			"That task has sent its five notifications.")
	}
	if perHour >= brokerstate.NotifyHourLimit {
		return NotifyResult{}, model.Refuse(http.StatusTooManyRequests, "rate_limited",
			"Too many agent notifications; wait for the hourly window.")
	}
	label := r.Title
	if label == "" && r.Root != nil {
		label = r.Root.Label
	}
	return b.sendNotify(ctx, id, label+": "+title, title, body, r.RootTerminalID, "agent-task-"+id, outboxsvc.PushDestination{})
}

// MachineNotify is POST /v1/orchestrator/notify: a root — which holds this
// machine's orchestrator token and no task secret — pushing one sentence to the
// person (the Swift app's `Orchestrator.agentNotify(title:body:sessionID:)`).
func (b *Broker) MachineNotify(ctx context.Context, title, body, session string) (NotifyResult, error) {
	return b.machineNotify(ctx, title, body, session, outboxsvc.PushDestination{})
}

func (b *Broker) machineNotify(ctx context.Context, title, body, session string, dest outboxsvc.PushDestination) (NotifyResult, error) {
	if err := notifyAllowed(b.Ledger.NotifyEnabled()); err != nil {
		return NotifyResult{}, err
	}
	if err := notifyFields(title, body); err != nil {
		return NotifyResult{}, err
	}
	if !b.Ledger.CanPush() {
		return NotifyResult{}, model.Refuse(http.StatusConflict, "not_subscribed",
			"No device has asked for notifications yet.")
	}
	if b.Ledger.Store == nil || b.Ledger.Store.Tasks == nil {
		return NotifyResult{}, model.StoreError(outboxsvc.ErrOutboxStoreUnavailable)
	}
	_, perHour, err := b.Ledger.Store.Tasks.NotificationCounts(ctx, machineNotifyTask)
	if err != nil {
		return NotifyResult{}, err
	}
	if perHour >= brokerstate.NotifyHourLimit {
		return NotifyResult{}, model.Refuse(http.StatusTooManyRequests, "rate_limited",
			"Too many agent notifications; wait for the hourly window.")
	}
	return b.sendNotify(ctx, machineNotifyTask, "Clawdline: "+title, title, body, session, "agent-root", dest)
}

// MachineNotifyBot spends exactly the same switch, hourly allowance and ledger
// as other agent notices, while keeping its tap out of terminal Sessions.
func (b *Broker) MachineNotifyBot(ctx context.Context, title, body, bot, conversation string) (NotifyResult, error) {
	if bot == "" || conversation == "" {
		return NotifyResult{}, model.Refuse(http.StatusBadRequest, "bad_request", "A Bot destination needs its current conversation.")
	}
	return b.machineNotify(ctx, title, body, "", outboxsvc.PushDestination{Bot: bot, Conversation: conversation})
}

// machineNotifyTask is the task id a root's own notification is recorded
// under: none. No task id is empty, so it cannot be mistaken for one.
const machineNotifyTask = ""

func notifyAllowed(enabled bool) error {
	if !enabled {
		return model.Refuse(http.StatusConflict, "agent_notify_disabled",
			"Agent notifications were turned off by the user. Turn them on in Notifications.")
	}
	return nil
}

// notifyFields is the two bounds every agent notification is held to.
func notifyFields(title, body string) error {
	if strings.TrimSpace(title) == "" || utf8.RuneCountInString(title) > brokerstate.NotifyTitleLimit {
		return model.Refuse(http.StatusBadRequest, "bad_request",
			"title must be non-empty and at most 80 characters.")
	}
	if strings.TrimSpace(body) == "" || utf8.RuneCountInString(body) > brokerstate.NotifyBodyLimit {
		return model.Refuse(http.StatusBadRequest, "bad_request",
			"body must be non-empty and at most 500 characters.")
	}
	return nil
}

// sendNotify pushes one notification and records it once a device took it.
func (b *Broker) sendNotify(ctx context.Context, task, displayed, title, body, terminal, tag string, dest outboxsvc.PushDestination) (NotifyResult, error) {
	if err := outboxsvc.Outside(); err != nil {
		return NotifyResult{}, err
	}
	sent, failed, err := b.Ledger.SendPush(ctx, displayed, body, terminal, tag, dest)
	if err != nil {
		return NotifyResult{}, model.Refuse(http.StatusBadGateway, "push_failed",
			"One or more push services did not accept the notification.")
	}
	if sent == 0 && failed == 0 {
		return NotifyResult{}, model.Refuse(http.StatusConflict, "not_subscribed",
			"No device has asked for notifications yet.")
	}
	if b.Ledger.Store == nil || b.Ledger.Store.Tasks == nil {
		return NotifyResult{}, model.StoreError(outboxsvc.ErrOutboxStoreUnavailable)
	}
	if _, _, err := b.Ledger.Store.Tasks.RecordNotification(ctx, task, title, body); err != nil {
		return NotifyResult{}, err
	}
	if failed > 0 {
		return NotifyResult{Sent: sent, Failed: failed}, model.RefuseWith(http.StatusBadGateway, "push_failed",
			"One or more push services did not accept the notification.",
			map[string]any{"sent": sent, "failed": failed})
	}
	return NotifyResult{Sent: sent, Failed: failed}, nil
}

// Inflight is every line of work outstanding in one repository.
func (b *Broker) Inflight(ctx context.Context, repo, exclude string) ([]beatsvc.InventoryRow, error) {
	rows, err := b.Maintenance.RowsMatching(ctx, repo, func(r brokerstate.Record) bool {
		if r.ID == exclude {
			return false
		}
		if !r.State.Terminal() {
			return true
		}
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
func (b *Broker) ReadInflight(ctx context.Context, project string) (string, []beatsvc.InventoryRow, error) {
	repo, err := b.Maintenance.RepositoryOf(ctx, project)
	if err != nil {
		return "", nil, err
	}
	rows, err := b.Inflight(ctx, repo, "")
	return repo, rows, err
}

// InflightFor is the per-task form: the repository comes from the task, so a
// child cannot ask about a repository it was not sent to.
func (b *Broker) InflightFor(ctx context.Context, id, secret string) (string, []beatsvc.InventoryRow, error) {
	r, _, err := b.Ledger.Authenticate(ctx, id, secret)
	if err != nil {
		return "", nil, err
	}
	repo := r.Repository
	if repo == "" {
		resolved, err := b.Ledger.Resources.Git.Toplevel(ctx, r.ProjectDir)
		if err != nil {
			return "", nil, model.Refuse(http.StatusConflict, "not_a_repository",
				"This task's directory is not inside a Git repository.")
		}
		repo = resolved
	}
	rows, err := b.Inflight(ctx, repo, id)
	return repo, rows, err
}
