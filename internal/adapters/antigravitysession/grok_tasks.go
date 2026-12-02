package antigravitysession

import (
	"sort"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/antigravityprocess"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// taskList holds the background-task list one Grok process last sent. Each
// process gets a list of its own, so a restored Session never shows what the
// process it replaced was running. It has its own lock because the client's
// reader writes it, and that reader must not wait on the conversation.
type taskList struct {
	mu    sync.Mutex
	tasks []antigravityprocess.BackgroundTask
}

func (l *taskList) set(tasks []antigravityprocess.BackgroundTask) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tasks = tasks
}

// grokShells is what the live Grok process still lists as running, newest
// first. Grok's background work is shown whether or not a turn runs: an idle
// Session with a build still going is the case the strip exists for. Called
// under c.mu.
func (c *conversation) grokShells() []session.Shell {
	if c.listed == nil || c.client == nil || c.client.Err() != nil {
		return nil
	}
	c.listed.mu.Lock()
	tasks := c.listed.tasks
	c.listed.mu.Unlock()
	var out []session.Shell
	for _, t := range tasks {
		if !t.Running() {
			continue
		}
		command, what := t.Command, t.Description
		if t.Kind == "monitor" && t.DisplayCommand != "" {
			// A monitor's command is often a whole script; Grok's own one-line
			// label for it is what its tasks pane shows.
			command = t.DisplayCommand
		}
		if what == command {
			what = ""
		}
		at := t.StartedAt
		if at.IsZero() {
			at = c.row.Activity.At
		}
		out = append(out, session.Shell{ID: t.ID, At: at, Command: command, What: what})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}
