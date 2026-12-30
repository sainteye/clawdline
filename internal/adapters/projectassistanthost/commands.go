package projectassistanthost

import (
	"context"
	"path/filepath"
	"time"

	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// transcriptCommands reads a Claude Code Bot's background commands from the
// files Claude Code writes for every session, the same files and rules a
// terminal Session's shells are read with (transcript.Shells). The Bot's
// native CLI runs as this account with its own Claude configuration, so its
// transcript is where the resolver (transcript.Host.RecordPath) finds a
// Claude session launched in the Bot's Project directory.
type transcriptCommands struct {
	home     string
	shells   *transcript.Shells
	profiles interface {
		ClaudeTranscriptRoot(context.Context, pa.Bot) (string, error)
	}
}

func newTranscriptCommands(profiles app.LoginProfiles) app.CommandReader {
	records := transcript.NewHost()
	if records.Home == "" {
		return nil
	}
	c := transcriptCommands{home: records.Home, shells: records.ShellFiles()}
	c.profiles, _ = profiles.(interface {
		ClaudeTranscriptRoot(context.Context, pa.Bot) (string, error)
	})
	return c
}

func (c transcriptCommands) path(ctx context.Context, source app.CommandSource) string {
	binding := source.Binding
	root := filepath.Join(c.home, ".claude")
	if binding.LoginProfile != "" {
		if c.profiles == nil {
			return ""
		}
		var err error
		root, err = c.profiles.ClaudeTranscriptRoot(ctx, pa.Bot{
			Key: binding.Fence.Key, Project: binding.Fence.Project, Agent: binding.Agent, LoginProfile: binding.LoginProfile,
		})
		if err != nil {
			return ""
		}
	}
	return transcript.ClaudePathInConfig(root, source.Directory, binding.NativeSessionID)
}

func (c transcriptCommands) Commands(ctx context.Context, source app.CommandSource) []app.BotCommand {
	return botCommands(c.shells.Commands(c.path(ctx, source), pa.EndedCommandWindow))
}

func (c transcriptCommands) UnfinishedCommands(ctx context.Context, source app.CommandSource, since time.Time) []app.BotCommand {
	return botCommands(c.shells.UnfinishedCommands(c.path(ctx, source), since))
}

func botCommands(found []transcript.Command) []app.BotCommand {
	out := make([]app.BotCommand, 0, len(found))
	for _, f := range found {
		out = append(out, app.BotCommand{ID: f.ID, Command: f.Command, What: f.What, Doing: f.Doing, At: f.At, Started: f.Started, Ended: f.Ended, ExitCode: f.ExitCode, Stopped: f.Stopped})
	}
	return out
}

func (c transcriptCommands) CommandOutput(ctx context.Context, source app.CommandSource, command string, window int64) (app.BotCommandOutput, bool) {
	path := c.path(ctx, source)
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
// A Bot without a running turn has none and reads no files.
func (h *Host) refreshCommands(ctx context.Context, bots []pa.Bot) error {
	h.mu.Lock()
	s := h.service
	h.mu.Unlock()
	if s == nil {
		return nil
	}
	var first error
	for _, bot := range bots {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.RefreshRunningCommands(ctx, bot); err != nil && first == nil {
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
	db := h.statusReader()
	afterMachine, afterBot := "", ""
	for {
		bots, hasMore, err := featurestore.ListBotHeads(ctx, db, h.o.MachineID, afterMachine, afterBot, pa.MaxPageRows)
		if err != nil {
			return err
		}
		if err = h.refreshCommands(ctx, bots); err != nil {
			return err
		}
		if !hasMore || len(bots) == 0 {
			return nil
		}
		last := bots[len(bots)-1].Key
		afterMachine, afterBot = last.MachineID, last.BotID
	}
}
