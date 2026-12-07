package projectassistants

import (
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// paCommandRoute reads /v1/project-assistants/{bot}/commands[/{id}]: the
// background commands a Bot's native Claude Code session started, and one
// command's output. Both are GETs; nothing here starts or stops a command.

func paWireBackgroundCommand(c app.BotCommand) contract.ProjectAssistantBackgroundCommand {
	out := contract.ProjectAssistantBackgroundCommand{ID: c.ID, At: c.At.Unix(), Command: c.Command, What: c.What, Doing: c.Doing, Ended: c.Ended, Stopped: c.Ended && c.Stopped}
	if !c.Started.IsZero() {
		out.StartedAt = c.Started.Unix()
	}
	if c.Ended && !c.Stopped && c.ExitCode != nil {
		out.ExitCode = int64(*c.ExitCode)
	}
	return out
}

func (h *projectAssistantHTTP) commandHTTP(r *http.Request, route paHTTPRoute) (any, error) {
	fields := []string{"machine_id"}
	if route.action == "command-output" && r.URL.Query().Has("bytes") {
		fields = append(fields, "bytes")
	}
	q, err := paHTTPQuery(r, fields...)
	if err != nil {
		return nil, err
	}
	key, err := h.queryKey(q, route)
	if err != nil {
		return nil, err
	}
	s := h.options.Service
	commands, err := s.BotCommands(r.Context(), key)
	if err != nil {
		return nil, err
	}
	out := contract.ProjectAssistantBackgroundCommandsResponse{ContractVersion: pa.ContractVersion, Commands: []contract.ProjectAssistantBackgroundCommand{}}
	for _, c := range commands {
		out.Commands = append(out.Commands, paWireBackgroundCommand(c))
	}
	if route.action == "command-output" {
		window := int64(transcript.ShellOutputDefault)
		if q.Has("bytes") {
			n, e := paHTTPNumber(q, "bytes")
			if e != nil {
				return nil, e
			}
			window = n
		}
		window = min(max(window, transcript.ShellOutputFloor), httptransport.CapacityLimit(capacity.SessionsShellOutputBytes))
		said, err := s.BotCommandOutput(r.Context(), key, route.offer, window)
		if err != nil {
			return nil, err
		}
		out.Output = &contract.ProjectAssistantBackgroundCommandOutput{Command: paWireBackgroundCommand(said.Command), Text: said.Text, Truncated: said.Truncated, Ended: said.Command.Ended, Signature: said.Signature}
	}
	return out, nil
}

// paServerOrCommandRoute is a Bot's dev-server route or its command route.

// serverOrCommandRead answers a read of a Bot's dev servers or its commands.
func (h *projectAssistantHTTP) serverOrCommandRead(r *http.Request, route paHTTPRoute) (any, error) {
	if strings.HasPrefix(route.action, "command-") {
		return h.commandHTTP(r, route)
	}
	return h.devServerHTTP(nil, r, route)
}
