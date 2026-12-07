package workflow

import (
	"context"

	"github.com/sainteye/clawdline/internal/domain/project"
)

type LaunchRecords interface {
	RecordWorkflowTerminal(ctx context.Context, id, terminal string) error
	BindWorkflowConversation(ctx context.Context, id, terminal, conversation string) error
	FailWorkflowLaunch(ctx context.Context, id string) error
}

type Prepared struct {
	ID, Text string
	records  LaunchRecords
}

func NewPrepared(id, text string, records LaunchRecords) Prepared {
	return Prepared{ID: id, Text: text, records: records}
}

// Wrap keeps the provider's argv, environment and prompt intact. The waiting
// parent carries only a launch ID so process observation can recover after a crash.
func (p Prepared) Wrap(command string) string {
	if p.ID == "" {
		return command
	}
	return "sh -c " + project.ShellQuoted(command+"; clawdline_workflow_status=$?; exit \"$clawdline_workflow_status\"") + " " + project.ShellQuoted("clawdline-workflow:"+p.ID)
}
func (p Prepared) Record(ctx context.Context, terminal string) error {
	if p.ID == "" {
		return nil
	}
	return p.records.RecordWorkflowTerminal(ctx, p.ID, terminal)
}

// Bind records a daemon-owned provider's exact native conversation before its first input.
// The same persisted launch ID is retained in its private context for recovery.
func (p Prepared) Bind(ctx context.Context, terminal, conversation string) error {
	if p.ID == "" {
		return nil
	}
	if err := p.Record(ctx, terminal); err != nil {
		return err
	}
	return p.records.BindWorkflowConversation(ctx, p.ID, terminal, conversation)
}
func (p Prepared) Fail(ctx context.Context) {
	if p.ID != "" {
		_ = p.records.FailWorkflowLaunch(ctx, p.ID)
	}
}
