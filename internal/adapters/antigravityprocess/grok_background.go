package antigravityprocess

import (
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/domain/session"
)

// Grok reports its own background work outside ACP's session/update. Each
// `_x.ai/session/update` whose sessionUpdate is `background_tasks` carries the
// whole list Grok keeps for the session: background commands
// (run_terminal_command with block_until_ms 0) and monitors, each with a
// status. Observed on Grok 4.7, 2026-12-02: a monitor that started the release
// gate was listed `running` for the three minutes Grok sat idle, and nothing
// else on the wire said so.
const grokExtensionUpdate = "_x.ai/session/update"

// BackgroundTask is one entry of Grok's list, as it was sent.
type BackgroundTask struct {
	ID             string
	Command        string
	DisplayCommand string
	Description    string
	Kind           string
	Status         string
	StartedAt      time.Time
}

// Running reports whether Grok still lists the task as going.
func (t BackgroundTask) Running() bool { return t.Status == "running" }

type grokBackgroundTask struct {
	ID             string `json:"task_id"`
	Command        string `json:"command"`
	DisplayCommand string `json:"display_command"`
	Description    string `json:"description"`
	Kind           string `json:"kind"`
	Status         string `json:"status"`
	StartedAt      string `json:"started_at"`
}

// grokBackgroundTasks answers the list one extension frame carries, and false
// for every other frame. A frame for another session, or one that does not
// parse, is not a list.
func (c *Client) grokBackgroundTasks(method, params json.RawMessage) ([]BackgroundTask, bool) {
	if c.opts.Assistant != session.AssistantGrok || !equalString(method, grokExtensionUpdate) {
		return nil, false
	}
	var p struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			Kind  string                `json:"sessionUpdate"`
			Tasks *[]grokBackgroundTask `json:"tasks"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &p) != nil || p.Update.Kind != "background_tasks" || p.Update.Tasks == nil {
		return nil, false
	}
	if id := c.SessionID(); id == "" || p.SessionID != id {
		return nil, false
	}
	out := make([]BackgroundTask, 0, len(*p.Update.Tasks))
	for _, t := range *p.Update.Tasks {
		if t.ID == "" {
			continue
		}
		started, _ := time.Parse(time.RFC3339Nano, t.StartedAt)
		out = append(out, BackgroundTask{ID: t.ID, Command: t.Command, DisplayCommand: t.DisplayCommand,
			Description: t.Description, Kind: t.Kind, Status: t.Status, StartedAt: started})
	}
	return out, true
}
