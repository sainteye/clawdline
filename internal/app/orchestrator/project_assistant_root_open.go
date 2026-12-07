package orchestrator

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// RootBotOwner records which Bot, turn and request opened a Root, so the
// opening Bot can be told once when the Root reports delivery.
type RootBotOwner struct {
	Fence         pa.Fence                   `json:"fence"`
	TurnID        string                     `json:"turn_id"`
	Command       pa.Command                 `json:"command"`
	RequestHash   string                     `json:"request_hash"`
	BotName       string                     `json:"bot_name,omitempty"`
	BotAppearance pa.Appearance              `json:"bot_appearance,omitzero"`
	BoardItemID   string                     `json:"board_item_id,omitempty"`
	AutoClose     *bool                      `json:"auto_close,omitempty"`
	PeerDispatch  pa.PeerDispatchAttribution `json:"peer_dispatch,omitzero"`
	PeerOrigin    bool                       `json:"peer_origin,omitempty"`
	Reminders     RootReminderConditions     `json:"reminders,omitempty"`
	// DeliveredAt is when the opening Bot accepted the delivery notice; it
	// is set on the stored row only, never in a request.
	DeliveredAt         int64                `json:"delivered_at,omitempty"`
	DeliveryID          string               `json:"delivery_id,omitempty"`
	DeliverySummary     string               `json:"delivery_summary,omitempty"`
	DeliveryClose       session.ReportClose  `json:"delivery_close,omitzero"`
	DeliveryReportFiles []session.ReportFile `json:"delivery_report_files,omitempty"`
	WorkInputRevision   int64                `json:"work_input_revision,omitempty"`
	CloseRequestedFor   string               `json:"close_requested_for,omitempty"`
}

func (b *Broker) launchAcceptedRoot(ctx context.Context, a RootAssignment, req RootAssignmentRequest, dir string) {
	launch, cancel := effectContext(ctx)
	go func() {
		defer cancel()
		b.finishRootAssignment(launch, a, req, dir)
		if rootChanged := b.rootChangedSink(); rootChanged != nil {
			outcome, done := recordContext(launch)
			defer done()
			if err := rootChanged(outcome, a.ID); err != nil {
				log.Printf("broker: Bot Root %s opening projection pending: %v", a.ID, err)
			}
		}
	}()
}

// AssistantRootLink is the chat strip's projection of a Bot-opened Root. Its
// TaskID is the Root Assignment id. Its delivery arrives as AssistantRootDelivery.
func AssistantRootLink(a RootAssignment) pa.WorkLink {
	if a.BotOwner == nil {
		return pa.WorkLink{}
	}
	model := a.Model
	if model == "default" {
		model = ""
	}
	link := pa.WorkLink{ID: a.ID, TaskID: a.ID, Fence: a.BotOwner.Fence, TurnID: a.BotOwner.TurnID, Title: a.Label,
		BoardItemID: a.BotOwner.BoardItemID, AutoClose: a.BotOwner.AutoClose, Project: filepath.Base(a.ProjectDir),
		Agent: a.Assistant, Model: model, Effort: a.ReasoningEffort, State: pa.WorkAccepted}
	if a.Executor != nil {
		link.WorkerTerminal = a.Executor.TerminalID
		link.StartedAt = time.Unix(a.Executor.OpenedAt, 0).UTC()
	}
	switch a.State {
	case AssignmentBriefed:
		link.State = pa.WorkExecuting
	case AssignmentAwaitingDialog:
		link.State = pa.WorkWaitingForPerson
	case AssignmentFailed:
		link.State, link.FailureReason = pa.WorkFailed, a.Failure
		if (a.Closure != nil && a.Closure.Method == "cancelled") || strings.HasPrefix(a.Failure, "cancelled:") {
			link.ReviewEndReason = assistantReviewCancelled
		}
		if a.Closure != nil && a.Closure.ClosedAt > 0 {
			link.FinishedAt = time.Unix(a.Closure.ClosedAt, 0).UTC()
		}
	}
	if a.BotOwner.DeliveredAt > 0 {
		link.State = pa.WorkCompleted
		link = RootDeliveryLink(link, a.BotOwner.DeliveryID, session.EffectiveReportClose(a.BotOwner.DeliveryClose), a.BotOwner.DeliveryReportFiles...)
		link.FinishedAt = time.Unix(a.BotOwner.DeliveredAt, 0).UTC()
		link.CloseScheduled = a.Closure == nil && a.BotOwner.CloseRequestedFor != "" && a.BotOwner.CloseRequestedFor == a.BotOwner.DeliveryID
	} else if a.State != AssignmentFailed && a.Closure != nil {
		link.State = pa.WorkUnknown
		if a.Closure.ClosedAt > 0 {
			link.FinishedAt = time.Unix(a.Closure.ClosedAt, 0).UTC()
		}
	}
	return link
}

// RootDeliveryLink binds the Bot result and its review to the same Root report.
func RootDeliveryLink(link pa.WorkLink, id string, close session.ReportClose, reportFiles ...session.ReportFile) pa.WorkLink {
	link.RootReportID, link.Close = id, close
	link.ResultMessageID = "work-result-" + link.ID
	if id != "" {
		link.ResultMessageID += "-" + id
	}
	if len(reportFiles) > 0 {
		link.ReportFiles = workReportFilesMeta(reportFiles)
	}
	return link
}

func workReportFilesMeta(files []session.ReportFile) []pa.WorkReportFile {
	if len(files) == 0 {
		return nil
	}
	out := make([]pa.WorkReportFile, 0, len(files))
	for _, f := range files {
		out = append(out, pa.WorkReportFile{Name: f.Name, Bytes: f.Bytes, SHA256: f.SHA256})
	}
	return out
}

// rootBotSection is appended to a Bot-opened Root's brief. It says who
// opened it and how the Bot hears back, and nothing that makes it a child.
func rootBotSection(owner RootBotOwner) string {
	name := owner.BotName
	if name == "" {
		name = "a Bot"
	}
	return "OPENED BY A BOT\nThe Bot " + name + " opened this Root for the person. You are an independently owned Root, not anybody's child: " +
		"the ordinary Root rules in this repository's instruction files apply, including integrating, pushing and recording landings when your scope calls for it. " +
		"The broker can remind the opening Bot about missing reports. When the work is finished and verified (including read-only investigation or deduplication with no code changes), run `clawdline session report --summary \"...\" --close ready`; that receipt is what tells " + name + ". If you landed code on main, add `--landed-commit <full SHA>` from the clean delivery checkout. If you already cleaned up that checkout or made no code changes, report from the clean Project checkout. If the Session genuinely needs to stay open, use `--close keep --close-reason <text>`, with `--close-until landing` only if it is waiting solely for landing. Omission means keep (not stated). / 完成驗證後（包含純查證、分析或避重且無程式碼變更）請執行 `clawdline session report --summary \"...\" --close ready`。只有在確實須保留 Session 時才使用 `--close keep --close-reason <原因>`（僅等落地時加 `--close-until landing`）；省略代表保留（未說明）。\n\n"
}

// RootAssignmentsForTerminals returns the latest launch recorded for each
// requested terminal. Callers still need to match the live process.
func (b *Broker) RootAssignmentsForTerminals(ctx context.Context, terminals []string) ([]RootAssignment, error) {
	rows, err := b.Store.LatestRootAssignmentsForTerminals(ctx, terminals)
	if err != nil {
		return nil, storeError(err)
	}
	out := make([]RootAssignment, 0, len(rows))
	for _, row := range rows {
		var a RootAssignment
		if err := json.Unmarshal(row.Record, &a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// A Bot Root's report and disappearance compete for the same assignment
// transaction. A report that wins records its delivery intent before replying.
func (b *Broker) recordSessionDelivery(ctx context.Context, row session.Session, delivery rootDeliveryPayload, reportFiles []session.ReportFile, event ledger.Event, push ledger.Effect) error {
	rows, err := b.RootAssignmentsForTerminals(ctx, []string{row.ID})
	if err != nil {
		return err
	}
	for _, a := range rows {
		if !matchesRootDelivery(a, row, delivery.At) {
			continue
		}
		if len(reportFiles) > 0 {
			meta, err := session.PersistReportFilesIn(b.reportFilesRoot(), filepath.Join("roots", a.ID), reportFiles)
			if err != nil {
				return refuseRaw(http.StatusBadRequest, err.Error(), err.Error())
			}
			delivery.ReportFiles = meta
		}
		payload, err := json.Marshal(delivery)
		if err != nil {
			return err
		}
		_, ids, err := b.Store.UpdateOpenedWithEffects(ctx, ledger.TableRootAssignments, a.ID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, []ledger.Effect, error) {
			var current RootAssignment
			if err := json.Unmarshal(o.Record, &current); err != nil {
				return nil, nil, nil, err
			}
			if !matchesRootDelivery(current, row, delivery.At) || current.Closure != nil {
				return nil, nil, nil, refuseRaw(http.StatusNotFound, "session_not_found", "No current assistant session named "+row.ID+".")
			}
			var report map[string]json.RawMessage
			if err := json.Unmarshal(event.Payload, &report); err != nil {
				return nil, nil, nil, err
			}
			report["work_input_revision"], _ = json.Marshal(a.BotOwner.WorkInputRevision)
			report["root_assignment_id"], _ = json.Marshal(a.ID)
			event.Payload, _ = json.Marshal(report)
			effects := []ledger.Effect{push}
			if current.BotOwner.DeliveredAt == 0 || delivery.ID != "" {
				effects = append(effects, ledger.Effect{Kind: EffectAssistantRootDelivered, Subject: current.ID, Payload: payload})
			}
			return &o, []ledger.Event{event}, effects, nil
		})
		if err == nil && len(ids) > 1 {
			// Run EffectAssistantRootDelivered immediately so the Bot receives
			// the Root report without waiting for the 30s unattended recovery;
			// leave ids[0] (EffectSessionDeliveryPush) for the idle-check beat.
			b.runRecorded(ctx, ids[1:])
		}
		return err
	}
	_, err = b.Store.AppendWithEffects(ctx, event, push)
	return err
}

func isOwnedACPTerminal(terminal, backend string) bool {
	return strings.HasPrefix(terminal, "owned:acp:") && (backend == "" || backend == string(session.BackendOwned))
}

func matchesRootDelivery(a RootAssignment, row session.Session, at int64) bool {
	if a.BotOwner == nil || a.Executor == nil || a.Executor.TerminalID != row.ID ||
		a.Assistant != string(row.Assistant) || (row.Backend != "" && a.Executor.Backend != string(row.Backend)) ||
		at < a.Executor.OpenedAt {
		return false
	}
	if row.ExpectedStart.IsZero() {
		return true
	}
	if isOwnedACPTerminal(a.Executor.TerminalID, a.Executor.Backend) {
		return rootOwnedProcessMatches(a, row.ExpectedStart)
	}
	return rootProcessMatches(a, row.ExpectedStart)
}

// parentRootAssignment associates a child dispatch with the Root executor
// already resolved for admission. Missing provenance leaves the link unknown.
func (b *Broker) parentRootAssignment(ctx context.Context, row session.Session) string {
	if b.Store == nil || row.ID == "" {
		return ""
	}
	roots, err := b.RootAssignmentsForTerminals(ctx, []string{row.ID})
	if err != nil {
		return ""
	}
	var match string
	for _, root := range roots {
		if root.Closure == nil && root.BotOwner != nil && b.RootExecutorMatches(root, row) {
			if match != "" {
				return ""
			}
			match = root.ID
		}
	}
	return match
}

// RootExecutorMatches restricts a terminal observation to the process that
// could have run the briefing, using the broker's ProcessPort when
// ExpectedStart was not already populated. A reused pane cannot inherit the
// assignment. Owned ACP terminal IDs are never reused; after a daemon restart
// they may rest with PID 0 or respawn with a newer process start.
func (b *Broker) RootExecutorMatches(a RootAssignment, row session.Session) bool {
	return RootExecutorMatchesWithProcessStart(a, row, b.processStartTime)
}

// RootExecutorMatchesWithProcessStart matches a terminal observation to a's
// recorded executor, falling back to processStart when row.ExpectedStart is zero.
func RootExecutorMatchesWithProcessStart(a RootAssignment, row session.Session, processStart func(int) time.Time) bool {
	if a.Executor == nil || row.ID != a.Executor.TerminalID || row.ConversationID == "" ||
		string(row.Assistant) != a.Assistant || string(row.Backend) != a.Executor.Backend {
		return false
	}
	if isOwnedACPTerminal(a.Executor.TerminalID, a.Executor.Backend) {
		if a.Executor.OpenedAt <= 0 || a.BriefedAt < a.Executor.OpenedAt {
			return false
		}
		if row.PID == 0 {
			return row.ExpectedStart.IsZero()
		}
		started := row.ExpectedStart
		if started.IsZero() && processStart != nil {
			started = processStart(row.PID)
		}
		return !started.IsZero() && rootOwnedProcessMatches(a, started)
	}
	if row.PID == 0 {
		return false
	}
	started := row.ExpectedStart
	if started.IsZero() && processStart != nil {
		started = processStart(row.PID)
	}
	return !started.IsZero() && rootProcessMatches(a, started)
}

func rootProcessMatches(a RootAssignment, started time.Time) bool {
	return a.Executor.OpenedAt > 0 && a.BriefedAt >= a.Executor.OpenedAt &&
		!started.Before(time.Unix(a.Executor.OpenedAt, 0).Add(-processStartTolerance)) &&
		!started.After(time.Unix(a.BriefedAt, 0).Add(processStartTolerance))
}

func rootOwnedProcessMatches(a RootAssignment, started time.Time) bool {
	return a.Executor.OpenedAt > 0 && a.BriefedAt >= a.Executor.OpenedAt &&
		!started.Before(time.Unix(a.Executor.OpenedAt, 0).Add(-processStartTolerance))
}
