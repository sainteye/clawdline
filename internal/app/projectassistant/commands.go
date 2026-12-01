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

// CommandReader reads the background commands of one native session, named
// by the Project directory it runs in and its native session ID.
type CommandReader interface {
	Commands(directory, nativeSessionID string) []BotCommand
	Running(directory, nativeSessionID string) int
	CommandOutput(directory, nativeSessionID, id string, window int64) (BotCommandOutput, bool)
}

// CommandRecords keeps how many background commands each Bot has running,
// so the roster shows the Bot working while one runs after its turn ended.
type CommandRecords interface {
	SetRunningCommands(context.Context, pa.BotKey, int64) error
}

type nativeCommandSession struct{ directory, id string }

// commandSessions are the native Claude Code sessions whose commands belong
// to this Bot's chat: its current and main bindings, unrevoked. A Bot on
// another agent has none.
func (s *Service) commandSessions(ctx context.Context, bot pa.Bot) ([]nativeCommandSession, error) {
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
	var natives []string
	for _, id := range ids {
		b, err := s.opts.Repository.Binding(ctx, bot.Key, id)
		if err != nil {
			if pa.Code(err) == pa.NotFound {
				continue
			}
			return nil, err
		}
		if b.Agent == pa.ClaudeCode && !b.Revoked && b.NativeSessionID != "" {
			natives = append(natives, b.NativeSessionID)
		}
	}
	if len(natives) == 0 {
		return nil, nil
	}
	resolved, err := s.opts.Projects.Resolve(ctx, pa.ProjectSelection{MachineID: bot.Project.MachineID, ProjectID: bot.Project.ProjectID})
	if err != nil || resolved.Directory == "" || resolved.Scope != bot.Project {
		return nil, nil
	}
	out := make([]nativeCommandSession, 0, len(natives))
	for _, id := range natives {
		out = append(out, nativeCommandSession{directory: resolved.Directory, id: id})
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
	sessions, err := s.commandSessions(ctx, bot)
	if err != nil {
		return nil, err
	}
	out := []BotCommand{}
	for _, n := range sessions {
		for _, c := range s.opts.Commands.Commands(n.directory, n.id) {
			out = append(out, labelled(c))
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
	sessions, err := s.commandSessions(ctx, bot)
	if err != nil {
		return BotCommandOutput{}, err
	}
	for _, n := range sessions {
		if out, ok := s.opts.Commands.CommandOutput(n.directory, n.id, id, window); ok {
			out.Command = labelled(out.Command)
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
	sessions, err := s.commandSessions(ctx, bot)
	if err != nil {
		return err
	}
	running := 0
	for _, n := range sessions {
		running += s.opts.Commands.Running(n.directory, n.id)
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
