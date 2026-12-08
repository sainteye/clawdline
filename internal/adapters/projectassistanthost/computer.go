package projectassistanthost

import (
	"context"
	"strings"
	"sync"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/computer"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// ComputerActorPrefix marks a computer actor that is a Bot.
const ComputerActorPrefix = "bot-"

// computerPolicyTimeout bounds one read of a Bot's computer grant.
const computerPolicyTimeout = 2 * time.Second

// ComputerAccess is the composition's private path to the computer bridge.
// Host calls it only from a bound tool of the current turn with an actor it
// derived itself; there is no route, token or BotID entry point. The actor
// registry it keeps is what the bridge's Bot liveness reads.
type ComputerAccess struct {
	Status func(ctx context.Context, actor computer.Actor) (app.ComputerStatus, error)
	Call   func(ctx context.Context, actor computer.Actor, call app.ComputerCall) (app.ComputerResult, error)
	// ReleaseActor frees whatever lock the actor holds, whatever its epoch.
	ReleaseActor func(actor computer.Actor)
	// NotifyTakeover tells the person, outside the chat, that this Bot asks
	// them to take the computer over. Nil leaves only the chat notice.
	NotifyTakeover func(ctx context.Context, key pa.BotKey, botName, turnID, reason string) error

	mu    sync.Mutex
	turns map[string]computerTurn
}

// computerTurn is the one running turn a Bot actor may hold the lock under.
type computerTurn struct {
	incarnation string
	fence       uint64
	sealed      context.Context
}

func (c *ComputerAccess) available() bool {
	return c != nil && c.Status != nil && c.Call != nil && c.ReleaseActor != nil
}

// ComputerActor is the Bot's computer actor for one turn, derived only from
// the Host's verified binding: never from a tool argument.
func ComputerActor(bot pa.Bot, f pa.Fence, turnID string) computer.Actor {
	return computer.Actor{Kind: computer.ActorBot, ID: ComputerActorPrefix + bot.Key.BotID, DisplayName: bot.Name,
		TurnFence: uint64(max(f.Generation, 0)), Incarnation: turnID}
}

// Live reports whether the actor's turn is the one still running for that
// Bot: the same turn and fence, and its provider execution not sealed. A
// finished, cancelled or replaced turn is not live, so its lock frees.
func (c *ComputerAccess) Live(actor computer.Actor) bool {
	if c == nil || actor.Kind != computer.ActorBot {
		return false
	}
	c.mu.Lock()
	t, ok := c.turns[actor.ID]
	c.mu.Unlock()
	return ok && t.incarnation == actor.Incarnation && t.fence == actor.TurnFence && t.sealed.Err() == nil
}

// BeginTurn records the actor's running turn and releases its lock as soon
// as the turn's provider execution ends, whatever ended it: a finished turn,
// a stop or a cancel. Host calls it when it binds a turn's computer tools.
func (c *ComputerAccess) BeginTurn(actor computer.Actor, sealed context.Context) {
	c.mu.Lock()
	if c.turns == nil {
		c.turns = map[string]computerTurn{}
	}
	c.turns[actor.ID] = computerTurn{incarnation: actor.Incarnation, fence: actor.TurnFence, sealed: sealed}
	c.mu.Unlock()
	context.AfterFunc(sealed, func() { c.leave(actor) })
}

func (c *ComputerAccess) leave(actor computer.Actor) {
	c.mu.Lock()
	if t, ok := c.turns[actor.ID]; ok && t.incarnation == actor.Incarnation && t.fence == actor.TurnFence {
		delete(c.turns, actor.ID)
	}
	c.mu.Unlock()
	c.ReleaseActor(actor)
}

// ComputerBotPolicy reads one Bot's current grant for the bridge, which
// asks before and again after every lock wait. A Bot that cannot be read is
// not granted.
func (h *Host) ComputerBotPolicy(actorID string) (computer.BotPolicy, bool) {
	id, ok := strings.CutPrefix(actorID, ComputerActorPrefix)
	if h == nil || !ok || id == "" {
		return computer.BotPolicy{}, false
	}
	h.mu.Lock()
	st := h.store
	h.mu.Unlock()
	if st == nil {
		return computer.BotPolicy{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), computerPolicyTimeout)
	defer cancel()
	bot, err := st.Bot(ctx, pa.BotKey{MachineID: h.o.MachineID, BotID: id})
	if err != nil {
		return computer.BotPolicy{}, false
	}
	return computer.BotPolicy{Enabled: bot.ComputerEnabled, AllowedApps: append([]string{}, bot.ComputerAllowedApps...)}, true
}

// computerScope keeps the computer to the Bot's own conversations: no room,
// no other machine's request, no scheduled or review binding of its own.
func computerScope(binding pa.ExecutionBinding, turn pa.Turn) error {
	if turn.Room != nil {
		return failure(pa.ScopeDenied, "computer_room")
	}
	if binding.SessionSlot != "" || scopedBrowserTurn(turn) {
		return failure(pa.ScopeDenied, "computer_session_slot")
	}
	switch turn.Origin {
	case "", pa.UserOrigin, pa.HostNoticeOrigin:
		return nil
	}
	return failure(pa.ScopeDenied, "computer_turn_origin")
}

// boundComputer is the current turn's computer tools.
type boundComputer struct {
	status   func(context.Context) (app.ComputerStatus, error)
	call     func(context.Context, app.ComputerCall) (app.ComputerResult, error)
	takeover func(context.Context, app.ComputerTakeoverRequest) (app.ComputerTakeoverResult, error)
}

// computerToolNames are the MCP tools a turn without computer access hides.
var computerToolNames = []string{"computer_status", "computer_call", "computer_request_takeover"}

// bindComputerTools binds the computer tools to this turn's derived actor.
// It runs after computeToolVisibility so an unavailable computer is hidden.
func (s *toolScope) bindComputerTools(tools *NativeWork) {
	h, q, turn, turnID, life, bound, journal, r := s.h, s.q, s.turn, s.turnID, s.life, s.bound, s.journal, s.r
	access := h.o.Computer
	if !access.available() || computerScope(q.Binding, turn) != nil {
		if tools.hiddenTools == nil {
			tools.hiddenTools = map[string]bool{}
		}
		for _, n := range computerToolNames {
			tools.hiddenTools[n] = true
		}
		return
	}
	actor := ComputerActor(q.Bot, q.Binding.Fence, turnID)
	access.BeginTurn(actor, life.sealed)
	enter := func(ctx context.Context, op string) (context.Context, context.CancelFunc, error) {
		ctx, cancel, e := bound(ctx)
		if e != nil {
			return nil, nil, e
		}
		if e = journal(ctx, op); e != nil {
			cancel()
			return nil, nil, e
		}
		return ctx, cancel, nil
	}
	tools.computer = &boundComputer{
		status: func(ctx context.Context) (app.ComputerStatus, error) {
			ctx, cancel, e := enter(ctx, "computerStatus")
			if e != nil {
				return app.ComputerStatus{}, e
			}
			defer cancel()
			return access.Status(ctx, actor)
		},
		call: func(ctx context.Context, call app.ComputerCall) (app.ComputerResult, error) {
			ctx, cancel, e := enter(ctx, "computerCall")
			if e != nil {
				return app.ComputerResult{}, e
			}
			defer cancel()
			return access.Call(ctx, actor, call)
		},
		takeover: func(ctx context.Context, req app.ComputerTakeoverRequest) (app.ComputerTakeoverResult, error) {
			// The lock is released first, whatever happens to the notice.
			access.ReleaseActor(actor)
			out := app.ComputerTakeoverResult{Released: true}
			ctx, cancel, e := enter(ctx, "computerTakeover")
			if e != nil {
				return out, e
			}
			defer cancel()
			text := computerTakeoverText(q.Bot.Name, req)
			id := "computer-takeover-" + q.Binding.Fence.BindingID + "-" + turnID
			if e = r.Publish(ctx, app.ProtocolEvent{ID: id, Fence: q.Binding.Fence, TurnID: turnID, Message: text, ForPerson: true}); e != nil {
				return out, e
			}
			out.Notified = true
			if access.NotifyTakeover != nil {
				if e = access.NotifyTakeover(ctx, q.Bot.Key, q.Bot.Name, turnID, req.Reason); e != nil {
					return out, e
				}
			}
			return out, nil
		},
	}
}

// computerTakeoverText is the person's notice. Reason and app are the Bot's
// own non-secret words, bounded so a notice stays short.
func computerTakeoverText(name string, req app.ComputerTakeoverRequest) string {
	reason := truncateRunes(strings.TrimSpace(req.Reason), 300)
	text := name + " asks you to take over the computer"
	if a := truncateRunes(strings.TrimSpace(req.App), 120); a != "" {
		text += " in " + a
	}
	if reason != "" {
		text += ": " + reason
	}
	return text + ". Open the Computer panel to take over."
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func (w NativeWork) ComputerStatus(ctx context.Context) (app.ComputerStatus, error) {
	if w.computer == nil {
		return app.ComputerStatus{}, failure(pa.Disabled, "computer_tools")
	}
	return w.computer.status(ctx)
}

func (w NativeWork) ComputerCall(ctx context.Context, call app.ComputerCall) (app.ComputerResult, error) {
	if w.computer == nil {
		return app.ComputerResult{}, failure(pa.Disabled, "computer_tools")
	}
	return w.computer.call(ctx, call)
}

func (w NativeWork) ComputerRequestTakeover(ctx context.Context, req app.ComputerTakeoverRequest) (app.ComputerTakeoverResult, error) {
	if w.computer == nil {
		return app.ComputerTakeoverResult{}, failure(pa.Disabled, "computer_tools")
	}
	return w.computer.takeover(ctx, req)
}
