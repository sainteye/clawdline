package projectassistant

import (
	"context"
	"regexp"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// BotCommand is one background command a Bot's native Claude Code session
// started: running, or ended within pa.EndedCommandWindow. Its command line
// and output are Claude Code's own files, read as a Session's shells are.
type BotCommand struct {
	ID      string
	Command string
	What    string
	// Doing is the last line it printed while running.
	Doing string
	// At is when its output file last changed; Started when it went to the
	// background, zero when the transcript did not say.
	At      time.Time
	Started time.Time
	Ended   bool
	// ExitCode is set when it exited with a code; Stopped when it ended
	// without one (killed, or left behind by a replaced native process).
	ExitCode *int
	Stopped  bool
}

// BotCommandOutput is the tail of one command's output file.
type BotCommandOutput struct {
	Command   BotCommand
	Text      string
	Truncated bool
	Signature string
}

// CommandSource identifies the native configuration and session from the
// stored execution binding. No caller supplies transcript paths.
type CommandSource struct {
	Directory string
	Binding   pa.ExecutionBinding
}

// CommandReader reads the background commands of one native session.
type CommandReader interface {
	Commands(context.Context, CommandSource) []BotCommand
	UnfinishedCommands(context.Context, CommandSource, time.Time) []BotCommand
	CommandOutput(context.Context, CommandSource, string, int64) (BotCommandOutput, bool)
}

// CommandRecords keeps how many background commands each Bot has running,
// so the roster can say a working Bot is running them.
type CommandRecords interface {
	SetRunningCommands(context.Context, pa.BotKey, int64) error
}

// nativeCommandSession is one native session's files, and since when its
// native process has been open: only while the Bot's active turn runs. The
// engine opens a native session for a turn and closes it when the turn ends,
// and Claude Code's background shells end with that process, often without
// writing an ending.
type nativeCommandSession struct {
	source    CommandSource
	live      bool
	liveSince time.Time
}

// commandClockSlack absorbs the difference between the turn's recorded start
// and the transcript's timestamps for a command its own turn started.
const commandClockSlack = 5 * time.Second

// settled is the command as its native process allows: one without an ending
// that started before the open process (or with none open) ended with the
// process that started it, stopped without a code.
func (n nativeCommandSession) settled(c BotCommand) BotCommand {
	if c.Ended || n.live && (c.Started.IsZero() || !c.Started.Before(n.liveSince.Add(-commandClockSlack))) {
		return c
	}
	c.Ended, c.Stopped, c.ExitCode, c.Doing = true, true, nil, ""
	return c
}

// commandSessions are the native Claude Code sessions whose commands belong
// to this Bot's chat: its current and main bindings, unrevoked. A Bot on
// another agent has none.
func commandSessions(ctx context.Context, s *Service, bot pa.Bot) ([]nativeCommandSession, error) {
	if s.opts.Commands == nil {
		return nil, nil
	}
	c, err := s.opts.Repository.Conversation(ctx, bot.Key, bot.ConversationID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, id := range []string{c.BindingID, c.MainBindingID} {
		if id != "" && (len(ids) == 0 || ids[0] != id) {
			ids = append(ids, id)
		}
	}
	var natives []pa.ExecutionBinding
	for _, id := range ids {
		b, err := s.opts.Repository.Binding(ctx, bot.Key, id)
		if err != nil {
			if pa.Code(err) == pa.NotFound {
				continue
			}
			return nil, err
		}
		if b.Agent == pa.ClaudeCode && !b.Revoked && b.NativeSessionID != "" {
			natives = append(natives, b)
		}
	}
	if len(natives) == 0 {
		return nil, nil
	}
	resolved, err := s.opts.Projects.Resolve(ctx, pa.ProjectSelection{MachineID: bot.Project.MachineID, ProjectID: bot.Project.ProjectID})
	if err != nil || resolved.Directory == "" || resolved.Scope != bot.Project {
		return nil, nil
	}
	live, since := false, time.Time{}
	if c.ActiveTurnID != "" {
		if t, err := s.opts.Repository.Turn(ctx, bot.Key, c.ActiveTurnID); err == nil && t.StartedAt != nil &&
			(t.State == pa.TurnRunning || t.State == pa.TurnWaitingPermission) {
			live, since = true, *t.StartedAt
		}
	}
	out := make([]nativeCommandSession, 0, len(natives))
	for _, binding := range natives {
		out = append(out, nativeCommandSession{source: CommandSource{Directory: resolved.Directory, Binding: binding}, live: live, liveSince: since})
	}
	return out, nil
}

// BotCommands lists the Bot's background commands for its chat.
func (s *Service) BotCommands(ctx context.Context, key pa.BotKey) ([]BotCommand, error) {
	if _, err := s.authorize(ctx, key, false); err != nil {
		return nil, err
	}
	bot, err := s.opts.Repository.Bot(ctx, key)
	if err != nil {
		return nil, err
	}
	sessions, err := commandSessions(ctx, s, bot)
	if err != nil {
		return nil, err
	}
	out := []BotCommand{}
	for _, n := range sessions {
		for _, c := range s.opts.Commands.Commands(ctx, n.source) {
			out = append(out, labelled(n.settled(c)))
		}
	}
	return out, nil
}

// BotCommandOutput is the tail of one of the Bot's background commands,
// read-only. An id none of its sessions announced is not found.
func (s *Service) BotCommandOutput(ctx context.Context, key pa.BotKey, id string, window int64) (BotCommandOutput, error) {
	if _, err := s.authorize(ctx, key, false); err != nil {
		return BotCommandOutput{}, err
	}
	bot, err := s.opts.Repository.Bot(ctx, key)
	if err != nil {
		return BotCommandOutput{}, err
	}
	if s.opts.Commands != nil && IsCommandNoticeID(id) {
		return commandNoticeOutput(ctx, s.opts.Repository, s.opts.Projects, s.opts.Commands, key, id, window)
	}
	sessions, err := commandSessions(ctx, s, bot)
	if err != nil {
		return BotCommandOutput{}, err
	}
	for _, n := range sessions {
		if out, ok := s.opts.Commands.CommandOutput(ctx, n.source, id, window); ok {
			out.Command = labelled(n.settled(out.Command))
			return out, nil
		}
	}
	return BotCommandOutput{}, serviceFailure(pa.NotFound, "command")
}

// commandNoticeOutput follows the persisted notice to its bound execution,
// so its log remains reachable after the Bot changes engines or resumes a turn.
func commandNoticeOutput(ctx context.Context, repo Repository, projects ProjectResolver, commands CommandReader, key pa.BotKey, id string, window int64) (BotCommandOutput, error) {
	x, err := repo.Export(ctx, key)
	if err != nil {
		return BotCommandOutput{}, err
	}
	for _, m := range x.Messages {
		if m.ID != id || m.Kind != pa.NoticeMessage || m.Notice == nil || m.Notice.Key != stoppedCommandNotice ||
			!sameSessionOwner(m.Fence, currentFence(x.Bot, x.Conversation)) {
			continue
		}
		binding, err := repo.Binding(ctx, key, m.Fence.BindingID)
		if err != nil {
			return BotCommandOutput{}, err
		}
		if binding.Fence != m.Fence || binding.Agent != pa.ClaudeCode || binding.Revoked || binding.NativeSessionID == "" {
			break
		}
		resolved, err := projects.Resolve(ctx, pa.ProjectSelection{MachineID: x.Bot.Project.MachineID, ProjectID: x.Bot.Project.ProjectID})
		if err != nil || resolved.Directory == "" || resolved.Scope != m.Fence.Project {
			break
		}
		if out, ok := commands.CommandOutput(ctx, CommandSource{Directory: resolved.Directory, Binding: binding}, m.Notice.CommandID, window); ok {
			out.Command = labelled((nativeCommandSession{}).settled(out.Command))
			return out, nil
		}
	}
	return BotCommandOutput{}, serviceFailure(pa.NotFound, "command")
}

// RefreshRunningCommands records how many background commands the Bot has
// running. It runs on the host's own tick with the host's authority, never
// for a wire request.
func (s *Service) RefreshRunningCommands(ctx context.Context, bot pa.Bot) error {
	records, ok := s.opts.Repository.(CommandRecords)
	if !ok || s.opts.Commands == nil {
		return nil
	}
	sessions, err := commandSessions(ctx, s, bot)
	if err != nil {
		return err
	}
	running := 0
	for _, n := range sessions {
		if !n.live {
			continue
		}
		for _, c := range s.opts.Commands.Commands(ctx, n.source) {
			if !n.settled(c).Ended {
				running++
			}
		}
	}
	return records.SetRunningCommands(ctx, bot.Key, int64(running))
}

// hidden stands where a label held a secret.
const hidden = "•••"

var (
	secretAssignment = regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:TOKEN|SECRET|PASSWORD|PASSWD|API_?KEY|ACCESS_?KEY|PRIVATE_?KEY|CREDENTIALS?|AUTH))=("[^"]*"|'[^']*'|\S+)`)
	secretFlag       = regexp.MustCompile(`(?i)(--?(?:[a-z0-9]+-)*(?:token|secret|password|passwd|api-?key|access-?key|auth))(=|\s+)("[^"]*"|'[^']*'|\S+)`)
	secretBearer     = regexp.MustCompile(`(?i)\b(bearer|basic|token)\s+[A-Za-z0-9._~+/=-]{8,}`)
	secretURLUser    = regexp.MustCompile(`://[^/\s:@]+:[^/\s@]+@`)
	secretPrefixed   = regexp.MustCompile(`\b(?:sk-|ghp_|gho_|ghs_|github_pat_|xox[abpr]-|AKIA|glpat-)[A-Za-z0-9_-]{8,}`)
)

// commandLabel is a command line as a chat line may show it, on the phone
// through Cloud too: values passed as secrets on it are replaced.
func commandLabel(line string) string {
	line = secretURLUser.ReplaceAllString(line, "://"+hidden+"@")
	line = secretAssignment.ReplaceAllString(line, "${1}="+hidden)
	line = secretFlag.ReplaceAllString(line, "${1}${2}"+hidden)
	line = secretBearer.ReplaceAllString(line, "${1} "+hidden)
	return secretPrefixed.ReplaceAllString(line, hidden)
}

func labelled(c BotCommand) BotCommand {
	c.Command, c.What, c.Doing = commandLabel(c.Command), commandLabel(c.What), commandLabel(c.Doing)
	return c
}
