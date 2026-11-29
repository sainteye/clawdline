package projectassistanthost

import (
	"strings"
	"sync"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// AgentCaller is a Bot whose own agent is running a turn now, found by that
// agent's native session id: the conversation id a shell command inside the
// turn carries in CLAUDE_CODE_SESSION_ID or CODEX_THREAD_ID. It lets that
// command act as the Bot on the caller side of a Session route. It never
// names a terminal, so nothing can be typed into it.
type AgentCaller struct {
	Key       pa.BotKey
	Name      string
	Assistant string
	Directory string
	// Work is the same execution-bound tool set the turn's MCP calls use, so
	// an effect such as showing a picture lands in the Bot's own chat under
	// the running turn's fence.
	Work NativeWork
}

type agentEntry struct {
	caller AgentCaller
	life   *workLifetime
}

// agentCallers is process-local and never persisted: an entry lives exactly
// as long as the turn's work lifetime, and a closed one is dropped on the
// next register or lookup. Its size is the number of open Bot executions.
type agentCallers struct {
	mu      sync.Mutex
	entries map[string]agentEntry
}

func (c *agentCallers) pruneLocked() {
	for id, e := range c.entries {
		if e.life.closed.Load() {
			delete(c.entries, id)
		}
	}
}

func (h *Host) registerAgent(id string, q app.OpenRequest, tools NativeWork, life *workLifetime) {
	id = strings.TrimSpace(id)
	if id == "" || life == nil || life.closed.Load() {
		return
	}
	c := &h.agents
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked()
	if c.entries == nil {
		c.entries = map[string]agentEntry{}
	}
	agent := q.Binding.Agent
	if agent == "" {
		agent = q.Bot.Agent
	}
	c.entries[id] = agentEntry{life: life, caller: AgentCaller{Key: q.Bot.Key, Name: q.Bot.Name,
		Assistant: string(agent), Directory: q.Directory, Work: tools}}
}

// AgentCaller resolves a conversation id to the Bot whose agent is running a
// turn under it. A finished, stopped or revoked turn is not found.
func (h *Host) AgentCaller(conversationID string) (AgentCaller, bool) {
	if h == nil || conversationID == "" {
		return AgentCaller{}, false
	}
	c := &h.agents
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked()
	e, ok := c.entries[conversationID]
	if !ok {
		return AgentCaller{}, false
	}
	return e.caller, true
}
