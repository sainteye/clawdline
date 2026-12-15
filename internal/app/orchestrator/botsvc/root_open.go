package botsvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type RootAssignmentJournal interface {
	LatestRootAssignmentsForTerminals(ctx context.Context, terminals []string) ([]ledger.Opened, error)
}

type RootDeliveryJournal interface {
	RootAssignmentJournal
	UpdateOpenedWithEffects(context.Context, string, string, func(ledger.Opened) (*ledger.Opened, []ledger.Event, []ledger.Effect, error)) (ledger.Opened, []int64, error)
	AppendWithEffects(context.Context, ledger.Event, ...ledger.Effect) ([]int64, error)
}

const EffectAssistantRootDelivered = "bot.root.delivered"

type RootDeliveryPayload struct {
	Summary      string               `json:"summary"`
	Terminal     string               `json:"terminal"`
	Conversation string               `json:"conversation,omitempty"`
	At           int64                `json:"at"`
	ID           string               `json:"report_id,omitempty"`
	Close        session.ReportClose  `json:"close,omitzero"`
	ReportFiles  []session.ReportFile `json:"report_files,omitempty"`
}

// processStartTolerance accounts for clock granularity when matching a launch
// record to a running process start time.
const processStartTolerance = 5 * time.Second

// AssistantRootLink is the chat strip's projection of a Bot-opened Root. Its
// TaskID is the Root Assignment id. Its delivery arrives as AssistantRootDelivery.
func AssistantRootLink(a model.RootAssignment) pa.WorkLink {
	if a.BotOwner == nil {
		return pa.WorkLink{}
	}
	modelName := a.Model
	if modelName == "default" {
		modelName = ""
	}
	link := pa.WorkLink{ID: a.ID, TaskID: a.ID, Fence: a.BotOwner.Fence, TurnID: a.BotOwner.TurnID, Title: a.Label,
		BoardItemID: a.BotOwner.BoardItemID, AutoClose: a.BotOwner.AutoClose, Project: filepath.Base(a.ProjectDir),
		Agent: a.Assistant, Model: modelName, Effort: a.ReasoningEffort, State: pa.WorkAccepted}
	if a.Executor != nil {
		link.WorkerTerminal = a.Executor.TerminalID
		link.StartedAt = time.Unix(a.Executor.OpenedAt, 0).UTC()
	}
	switch a.State {
	case model.AssignmentBriefed:
		link.State = pa.WorkExecuting
	case model.AssignmentAwaitingDialog:
		link.State = pa.WorkWaitingForPerson
	case model.AssignmentFailed:
		link.State, link.FailureReason = pa.WorkFailed, a.Failure
		if (a.Closure != nil && a.Closure.Method == "cancelled") || strings.HasPrefix(a.Failure, "cancelled:") {
			link.ReviewEndReason = ReviewCancelled
		}
		if a.Closure != nil && a.Closure.ClosedAt > 0 {
			link.FinishedAt = time.Unix(a.Closure.ClosedAt, 0).UTC()
		}
	}
	if a.BotOwner.DeliveredAt > 0 {
		link.State = pa.WorkCompleted
		link = RootDeliveryLink(link, a.BotOwner.DeliveryID, session.EffectiveReportClose(a.BotOwner.DeliveryClose), a.BotOwner.DeliveryReportFiles...)
		link.FinishedAt = time.Unix(a.BotOwner.DeliveredAt, 0).UTC()
		link.CloseScheduled = a.Closure == nil && a.BotOwner.CloseRequestedFor != "" &&
			(a.BotOwner.CloseRequestedFor == a.BotOwner.DeliveryID ||
				a.BotOwner.DeliveryID == "" && strings.HasPrefix(a.BotOwner.CloseRequestedFor, "legacy:"))
	} else if a.State != model.AssignmentFailed && a.Closure != nil {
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
		link.ReportFiles = WorkReportFilesMeta(reportFiles)
	}
	return link
}

func WorkReportFilesMeta(files []session.ReportFile) []pa.WorkReportFile {
	if len(files) == 0 {
		return nil
	}
	out := make([]pa.WorkReportFile, 0, len(files))
	for _, f := range files {
		out = append(out, pa.WorkReportFile{Name: f.Name, Bytes: f.Bytes, SHA256: f.SHA256})
	}
	return out
}

// RootBotSection is appended to a Bot-opened Root's brief. It says who
// opened it and how the Bot hears back, and nothing that makes it a child.
func RootBotSection(owner model.RootBotOwner) string {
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
func RootAssignmentsForTerminals(ctx context.Context, journal RootAssignmentJournal, terminals []string) ([]model.RootAssignment, error) {
	if journal == nil {
		return nil, model.StoreError(errors.New("root assignment store unavailable"))
	}
	rows, err := journal.LatestRootAssignmentsForTerminals(ctx, terminals)
	if err != nil {
		return nil, model.StoreError(err)
	}
	out := make([]model.RootAssignment, 0, len(rows))
	for _, row := range rows {
		var a model.RootAssignment
		if err := json.Unmarshal(row.Record, &a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// A Bot Root's report and disappearance compete for the same assignment
// transaction. A report that wins records its delivery intent before replying.
func RecordSessionDelivery(ctx context.Context, journal RootDeliveryJournal, durableDir string, runRecorded func(context.Context, []int64), row session.Session, delivery RootDeliveryPayload, reportFiles []session.ReportFile, event ledger.Event, push ledger.Effect) error {
	rows, err := RootAssignmentsForTerminals(ctx, journal, []string{row.ID})
	if err != nil {
		return err
	}
	for _, a := range rows {
		if !MatchesRootDelivery(a, row, delivery.At) {
			continue
		}
		if len(reportFiles) > 0 {
			meta, err := session.PersistReportFilesIn(durableDir, filepath.Join("roots", a.ID), reportFiles)
			if err != nil {
				return model.RefuseRaw(http.StatusBadRequest, err.Error(), err.Error())
			}
			delivery.ReportFiles = meta
		}
		payload, err := json.Marshal(delivery)
		if err != nil {
			return err
		}
		_, ids, err := journal.UpdateOpenedWithEffects(ctx, ledger.TableRootAssignments, a.ID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, []ledger.Effect, error) {
			var current model.RootAssignment
			if err := json.Unmarshal(o.Record, &current); err != nil {
				return nil, nil, nil, err
			}
			if !MatchesRootDelivery(current, row, delivery.At) || current.Closure != nil {
				return nil, nil, nil, model.RefuseRaw(http.StatusNotFound, "session_not_found", "No current assistant session named "+row.ID+".")
			}
			var report map[string]json.RawMessage
			if err := json.Unmarshal(event.Payload, &report); err != nil {
				return nil, nil, nil, err
			}
			report["work_input_revision"], _ = json.Marshal(current.BotOwner.WorkInputRevision)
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
			runRecorded(ctx, ids[1:])
		}
		return err
	}
	_, err = journal.AppendWithEffects(ctx, event, push)
	return err
}

func isOwnedACPTerminal(terminal, backend string) bool {
	return strings.HasPrefix(terminal, "owned:acp:") && (backend == "" || backend == string(session.BackendOwned))
}

func MatchesRootDelivery(a model.RootAssignment, row session.Session, at int64) bool {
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

// RootExecutorMatchesWithProcessStart matches a terminal observation to a's
// recorded executor, falling back to processStart when row.ExpectedStart is zero.
func RootExecutorMatchesWithProcessStart(a model.RootAssignment, row session.Session, processStart func(int) time.Time) bool {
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

func rootProcessMatches(a model.RootAssignment, started time.Time) bool {
	return a.Executor.OpenedAt > 0 && a.BriefedAt >= a.Executor.OpenedAt &&
		!started.Before(time.Unix(a.Executor.OpenedAt, 0).Add(-processStartTolerance)) &&
		!started.After(time.Unix(a.BriefedAt, 0).Add(processStartTolerance))
}

func rootOwnedProcessMatches(a model.RootAssignment, started time.Time) bool {
	return a.Executor.OpenedAt > 0 && a.BriefedAt >= a.Executor.OpenedAt &&
		!started.Before(time.Unix(a.Executor.OpenedAt, 0).Add(-processStartTolerance))
}
