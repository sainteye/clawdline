package projectassistanthost

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// transcriptCommands reads a Claude Code Bot's background commands from the
// files Claude Code writes for every session, the same files and rules a
// terminal Session's shells are read with (transcript.Shells). The Bot's
// native CLI runs as this account with its own Claude configuration, so its
// transcript is where the resolver (transcript.Host.RecordPath) finds a
// Claude session launched in the Bot's Project directory.
type transcriptCommands struct {
	records *transcript.Host
	shells  *transcript.Shells
}

func newTranscriptCommands() app.CommandReader {
	records := transcript.NewHost()
	if records.Home == "" {
		return nil
	}
	return transcriptCommands{records: records, shells: records.ShellFiles()}
}

func (c transcriptCommands) path(directory, id string) string {
	return c.records.RecordPath(session.Session{Assistant: session.AssistantClaude, ConversationID: id, CWD: directory})
}

func (c transcriptCommands) Running(directory, id string) int {
	return len(c.shells.Running(c.path(directory, id)))
}

func (c transcriptCommands) Commands(directory, id string) []app.BotCommand {
	found := c.shells.Commands(c.path(directory, id), pa.EndedCommandWindow)
	out := make([]app.BotCommand, 0, len(found))
	for _, f := range found {
		out = append(out, app.BotCommand{ID: f.ID, Command: f.Command, What: f.What, Doing: f.Doing, At: f.At, Started: f.Started, Ended: f.Ended, ExitCode: f.ExitCode, Stopped: f.Stopped})
	}
	return out
}

func (c transcriptCommands) CommandOutput(directory, id, command string, window int64) (app.BotCommandOutput, bool) {
	path := c.path(directory, id)
	out, ok := c.shells.Output(path, command, window)
	if !ok {
		return app.BotCommandOutput{}, false
	}
	row := app.BotCommand{ID: out.Shell.ID, Command: out.Shell.Command, What: out.Shell.What, Doing: out.Shell.Doing, At: out.Shell.At, Ended: out.Ended}
	for _, f := range c.shells.Commands(path, pa.EndedCommandWindow) {
		if f.ID == command {
			row.Started, row.ExitCode, row.Stopped = f.Started, f.ExitCode, f.Stopped
		}
	}
	if row.Ended && row.ExitCode == nil {
		row.Stopped = true
	}
	return app.BotCommandOutput{Command: row, Text: out.Text, Truncated: out.Truncated, Signature: out.Signature}, true
}

// refreshCommands records every listed Bot's running background commands.
// A Bot with none costs one directory listing (transcript.Shells.Running).
func (h *Host) refreshCommands(ctx context.Context, bots []pa.BotSummary) error {
	h.mu.Lock()
	s := h.service
	h.mu.Unlock()
	if s == nil {
		return nil
	}
	var first error
	for _, b := range bots {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.RefreshRunningCommands(ctx, b.Bot); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// RefreshCommands reads every listed Bot's running background commands now,
// as the routine tick does every pa.CommandWatchTicks ticks.
func (h *Host) RefreshCommands(ctx context.Context) error {
	h.mu.Lock()
	st := h.store
	h.mu.Unlock()
	if st == nil {
		return failure(pa.Disabled, "feature")
	}
	query := pa.ListBots{MachineID: h.o.MachineID, PageSize: pa.MaxPageRows}
	for {
		page, err := st.List(ctx, query)
		if err != nil {
			return err
		}
		if err = h.refreshCommands(ctx, page.Items); err != nil {
			return err
		}
		if page.NextCursor == "" {
			return nil
		}
		query.Cursor = page.NextCursor
	}
}
