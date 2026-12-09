package orchestrator

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

func outboxReading(rd brokerstate.Reading) outboxsvc.TerminalReading {
	return outboxsvc.TerminalReading{Sessions: rd.Sessions, SourceComplete: rd.SourceComplete, At: rd.At}
}

func batchTask(r brokerstate.Record) outboxsvc.BatchTask {
	return outboxsvc.BatchTask{ID: r.ID, BatchID: r.BatchID, RootTerminalID: r.RootTerminalID, Title: r.Title, State: r.State}
}

func (b *Broker) BatchFinishedEffects(tx ports.BrokerTaskTx, finished brokerstate.Record) ([]ledger.Effect, error) {
	return outboxsvc.BatchFinishedEffects(tx, batchTask(finished), b.Host.NotificationLanguage, func(raw json.RawMessage) (outboxsvc.BatchTask, error) {
		r, err := brokerstate.Decode(raw)
		return batchTask(r), err
	})
}

const milestoneVerbatimLines = outboxsvc.MilestoneVerbatimLines

func ParseMilestoneSummary(data []byte) map[string]string {
	return outboxsvc.ParseMilestoneSummary(data, brokerstate.MilestoneSections)
}

func MilestoneNamingText(h brokerstate.Handoff) (string, bool) {
	return outboxsvc.MilestoneNamingText(h.Dir, h.Milestone, brokerstate.MilestoneSummaryLimit, brokerstate.MilestoneSections)
}

// DispatchPairingAgent writes the brief for one hand-off and admits it as a
// detached task.
func (b *Broker) DispatchPairingAgent(ctx context.Context, run outboxsvc.PairingAgentRun) (dispatchsvc.Dispatched, error) {
	if !model.IsTaskID(run.TaskID) {
		return dispatchsvc.Dispatched{}, model.Refuse(http.StatusUnprocessableEntity, "bad_task",
			"task_id must be a lowercase UUID.")
	}
	if strings.TrimSpace(run.Offer) == "" || strings.TrimSpace(run.MachineID) == "" {
		return dispatchsvc.Dispatched{}, model.Refuse(http.StatusUnprocessableEntity, "bad_task",
			"A pairing hand-off names the machine and carries the offer.")
	}
	brief := outboxsvc.PairingBrief(run, brokerstate.Protocol)
	if err := b.Dispatch.WriteBriefOnce(run.TaskID, brief); err != nil {
		return dispatchsvc.Dispatched{}, model.Refuse(http.StatusInternalServerError, "internal",
			"Could not write the pairing task file.")
	}
	req := dispatchsvc.DispatchRequest{TaskID: run.TaskID, Secret: brokerstate.NewSecret(), Detached: true}
	if inv, err := b.Maintenance.ReadInventory(ctx, run.ProjectDir, nil); err == nil {
		req.Generation, req.Offered = inv.Generation, true
	}
	return b.Dispatch.Dispatch(ctx, req)
}

func PairingAgentProgressOf(r brokerstate.Record) outboxsvc.PairingAgentProgress {
	return outboxsvc.PairingAgentProgressOf(outboxsvc.PairingTask{
		Kind: r.Kind, Instructions: r.Instructions, Verdict: r.Verdict, SpawnError: r.SpawnError,
		Result: r.Result, State: r.State, AwaitingDialogSince: r.AwaitingDialogSince, AcceptedAt: r.AcceptedAt,
	})
}

// OpenRemoteTask opens the target machine's own Agent in a locally resolved
// Project. The caller must first claim the peer receipt and save the target
// task. An uncertain opening is never retried under that claim.
func (b *Broker) OpenRemoteTask(ctx context.Context, taskID, projectDir string,
	body agenthandoff.TaskBody) (terminalID string, err error) {
	return outboxsvc.OpenRemoteTask(ctx, b.Ledger.Dir, taskID, projectDir, body, outboxsvc.RemoteTaskHost{
		WriteBrief: brokerstate.WriteFileSync,
		Open: func(ctx context.Context, projectDir, taskID, assistant, readDir string) (string, error) {
			opened, err := b.Coordination.OpenSession(ctx, projectDir, dispatchsvc.SessionName("remote", taskID), assistant, "", "", []string{readDir})
			return opened.TerminalID, err
		},
		Wait: func(ctx context.Context, terminalID, assistant string) error {
			return b.Coordination.WaitComposerOrDialog(ctx, terminalID, assistant, dispatchsvc.ComposerWait)
		},
		Type: b.Host.TypeLine,
	})
}
