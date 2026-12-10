package cloudhttp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// PeerTaskStartOpen is called only after target admission and a durable
// receipt claim. The target resolves the Project locally and saves its own
// task record before starting any Agent process.
func (s *Service) PeerTaskStartOpen(ctx context.Context, start agenthandoff.TaskStart,
	raw []byte) (string, string, error) {
	if s.runtime.Broker == nil || s.stateDir == "" || start.TargetMachineID != s.executionMachine() {
		return "", "", errors.New("peer_task_target_unavailable")
	}
	body, err := agenthandoff.ParseTaskBody(raw)
	if err != nil {
		return "", "", err
	}
	projectDir, ok := s.runtime.ProjectDir(ctx, start.TargetProjectID)
	if !ok || !filepath.IsAbs(projectDir) {
		return "", "", errors.New("peer_task_project_unavailable")
	}
	info, err := os.Stat(projectDir)
	if err != nil || !info.IsDir() {
		return "", "", errors.New("peer_task_project_unavailable")
	}
	st, err := s.openPeerStore()
	if err != nil {
		return "", "", err
	}
	defer st.Close()
	if err := st.acceptRemoteTask(ctx, start, raw); err != nil {
		return "", "", err
	}
	terminalID, err := s.runtime.Broker.Actions.OpenRemoteTask(ctx, start.TaskID, projectDir, body)
	if err != nil {
		return "", "", err
	}
	// The terminal opened, but its current process still needs a fresh kernel
	// pin. An uncertain observation never turns into a claimed opening.
	inv := s.runtime.FreshReading(ctx)
	items := make([]session.Session, 0, len(inv.Sessions))
	for _, item := range inv.Sessions {
		if item.IsAssistant() {
			items = append(items, item)
		}
	}
	generation := s.runtime.ObserveExecutions(ctx, inv, items)[terminalID]
	if generation == "" {
		return "", "", errors.New("peer_task_opening_unverified")
	}
	if err := st.MarkRemoteTaskOpened(context.WithoutCancel(ctx), start.TaskID, terminalID, generation); err != nil {
		return "", "", err
	}
	return terminalID, generation, nil
}

// PeerTaskNotice wakes the exact source execution with an idempotent broker
// message. It carries only a task ID; the Agent reads the durable result from
// the local daemon before reporting anything to the person.
func (s *Service) PeerTaskNotice(ctx context.Context, start agenthandoff.TaskStart) error {
	if s.runtime.Broker == nil || start.Source.MachineID != s.executionMachine() {
		return errors.New("peer_task_notice_unavailable")
	}
	if err := s.CloudAdmitExecution(ctx, start.Source.MachineID,
		start.Source.SessionID, start.Source.ExecutionGeneration); err != nil {
		return err
	}
	body, err := json.Marshal(struct {
		Protocol string `json:"protocol"`
		Kind     string `json:"kind"`
		TaskID   string `json:"task_id"`
		ReadWith string `json:"read_with"`
	}{Protocol: "clawdline.remote_notice", Kind: "finished", TaskID: start.TaskID,
		ReadWith: "clawdline remote show " + start.TaskID})
	if err != nil {
		return err
	}
	_, err = s.runtime.Broker.Actions.RemoteTaskNotice(ctx, start.Source.SessionID,
		string(body), "remote-task-finish-"+start.TaskID)
	return err
}

// PeerTaskMessageNotice wakes either owner of an existing remote task.
func (s *Service) PeerTaskMessageNotice(ctx context.Context, event agenthandoff.TaskEvent) error {
	if s.runtime.Broker == nil || event.Recipient.MachineID != s.executionMachine() {
		return errors.New("peer_task_notice_unavailable")
	}
	if err := s.CloudAdmitExecution(ctx, event.Recipient.MachineID, event.Recipient.SessionID, event.Recipient.ExecutionGeneration); err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"protocol": "clawdline.remote_notice", "kind": "message", "task_id": event.Start.TaskID, "request_id": event.RequestID, "read_with": "clawdline remote show " + event.Start.TaskID})
	if err != nil {
		return err
	}
	_, err = s.runtime.Broker.Actions.RemoteTaskNotice(ctx, event.Recipient.SessionID, string(body), "remote-task-message-"+event.Start.TaskID+"-"+event.RequestID)
	return err
}
