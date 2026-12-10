package projectassistanthost

import (
	"context"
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
	Key         pa.BotKey
	Name        string
	Assistant   string
	Directory   string
	PeerRequest bool
	Fence       pa.Fence
	TurnID      string
	TurnAlive   func() bool
	// Outputs publishes through the running turn's send_file in the
	// conversation that owns the turn.
	Outputs app.OutputTools
	// work is the running turn's own tools; Dispatch reaches dispatch_work.
	work          NativeWork
	resolveSecret func(context.Context, string) (string, func(context.Context) error, int, string, string)
}

// Dispatch is the running turn's dispatch_work with the request a
// `clawdline dispatch` brief carries: the same turn fence, destination,
// person-authority and claims admission, receipt and chat link as the tool.
func (a AgentCaller) Dispatch(ctx context.Context, id, title, brief string, claims []string, persona string) (pa.WorkLink, error) {
	return a.work.DispatchWithPersona(ctx, id, title, brief, claims, "", persona)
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
	fence := tools.turnFence
	if fence == (pa.Fence{}) {
		fence = q.Binding.Fence
	}
	alive := func() bool {
		return !life.closed.Load() && (life.sealed == nil || life.sealed.Err() == nil)
	}
	h.mu.Lock()
	st := h.store
	h.mu.Unlock()
	botKey := q.Bot.Key
	peerReq := tools.peerRequest
	clock := h.o.Clock
	c.entries[id] = agentEntry{life: life, caller: AgentCaller{Key: botKey, Name: q.Bot.Name,
		Assistant: string(agent), Directory: q.Directory, PeerRequest: peerReq,
		Fence: fence, TurnID: tools.turnID, TurnAlive: alive, Outputs: tools, work: tools,
		resolveSecret: func(ctx context.Context, handoffID string) (string, func(context.Context) error, int, string, string) {
			return resolveAgentSecretHandoff(ctx, st, clock, botKey, peerReq, alive, handoffID)
		}}}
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

// CallbackAgent resolves the execution id that was inherited by the launching shell.
func (h *Host) CallbackAgent(bindingID string) (AgentCaller, bool) {
	if h == nil || bindingID == "" {
		return AgentCaller{}, false
	}
	c := &h.agents
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked()
	for _, entry := range c.entries {
		if entry.caller.Fence.BindingID == bindingID && entry.caller.TurnAlive() {
			return entry.caller, true
		}
	}
	return AgentCaller{}, false
}
