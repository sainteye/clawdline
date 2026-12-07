package projectassistants

import (
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func paWireWorkLink(value pa.WorkLink) contract.ProjectAssistantWorkLink {
	var out contract.ProjectAssistantWorkLink
	out.ID = value.ID
	out.Fence = paWireFence(value.Fence)
	out.TurnID = value.TurnID
	out.TaskID = value.TaskID
	out.BoardItemID = value.BoardItemID
	out.State = contract.ProjectAssistantWorkState(value.State)
	out.ResultMessageID = value.ResultMessageID
	out.ContinuationEnabled = value.ContinuationEnabled
	out.AutoClose = value.AutoClose == nil || *value.AutoClose
	if value.Close.Decision != "" {
		out.Close = &value.Close
	}
	out.CloseBlocker = value.CloseBlocker
	out.ReportRound = int64(value.ReportRound)
	out.ReportStatus = value.ReportStatus
	out.DeliveryUnknown = value.DeliveryUnknown
	out.ReviewEndReason = value.ReviewEndReason
	if !value.ReviewDeadline.IsZero() {
		out.ReviewDeadline = value.ReviewDeadline.UTC().Format(time.RFC3339Nano)
	}
	out.LandingCommit = value.LandingCommit
	out.Title = value.Title
	out.DeliveryCommit = value.DeliveryCommit
	out.LandingTarget = value.LandingTarget
	out.WorkerTerminal = value.WorkerTerminal
	out.WorkerSession = value.WorkerSession
	out.Agent = value.Agent
	out.Model = value.Model
	out.Effort = value.Effort
	out.TargetProjectID = value.TargetProjectID
	out.Project = value.Project
	out.Landing = value.Landing
	out.LandingNote = value.LandingNote
	out.FailureReason = contract.BrokerSpawnFailureReason(value.FailureReason)
	if len(value.ReportFiles) > 0 {
		out.ReportFiles = make([]contract.ProjectAssistantWorkReportFile, len(value.ReportFiles))
		for i, rf := range value.ReportFiles {
			out.ReportFiles[i] = contract.ProjectAssistantWorkReportFile{
				Name:   rf.Name,
				Bytes:  int64(rf.Bytes),
				Sha256: rf.SHA256,
			}
		}
	}
	if !value.StartedAt.IsZero() {
		out.StartedAt = value.StartedAt.UTC().Format(time.RFC3339Nano)
	}
	if !value.FinishedAt.IsZero() {
		out.FinishedAt = value.FinishedAt.UTC().Format(time.RFC3339Nano)
	}
	return out
}

func paWireWorkEvent(value *pa.WorkEvent) *contract.ProjectAssistantWorkEvent {
	if value == nil {
		return nil
	}
	out := &contract.ProjectAssistantWorkEvent{TaskID: value.TaskID, Kind: contract.ProjectAssistantWorkEventKind(value.Kind),
		Title: value.Title, Round: int64(value.Round), Status: value.Status, State: contract.ProjectAssistantWorkState(value.State),
		Summary: value.Summary, Commit: value.Commit, CloseBlocker: value.CloseBlocker,
		FailureReason: contract.BrokerSpawnFailureReason(value.FailureReason),
		Reminder:      contract.ProjectAssistantWorkReminder(value.Reminder), SessionState: value.SessionState}
	if value.Close.Decision != "" {
		c := value.Close
		out.Close = &c
	}
	for _, f := range value.ReportFiles {
		out.ReportFiles = append(out.ReportFiles, contract.ProjectAssistantWorkReportFile{Name: f.Name, Bytes: int64(f.Bytes), Sha256: f.SHA256})
	}
	return out
}
