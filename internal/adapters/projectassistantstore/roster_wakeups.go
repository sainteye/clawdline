package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type rosterListener struct {
	machine string
	wake    chan struct{}
}

type chatAddress struct {
	key          pa.BotKey
	conversation string
}

type chatChangesKey struct{}

// Events can reach multiple Bots in one transaction, including the parent's
// report from a background worker. Collect addresses inside the transaction
// and wake them only after that transaction succeeds.
func captureChatChanges(ctx context.Context) context.Context {
	var pending map[chatAddress]struct{}
	return context.WithValue(ctx, chatChangesKey{}, &pending)
}

func recordChatChange(ctx context.Context, a aggregate, event pa.Event) {
	if !pa.WakesChat(event.Kind) {
		return
	}
	pending, ok := ctx.Value(chatChangesKey{}).(*map[chatAddress]struct{})
	if !ok {
		return
	}
	var turnID string
	switch {
	case event.Message != nil:
		turnID = event.Message.TurnID
	case event.Permission != nil:
		turnID = event.Permission.TurnID
	case event.Turn != nil:
		turnID = event.Turn.ID
	}
	if a.Turns[turnID].Room != nil {
		return
	}
	if *pending == nil {
		*pending = make(map[chatAddress]struct{})
	}
	(*pending)[chatAddress{event.Fence.Key, event.Fence.ConversationID}] = struct{}{}
}

type rosterBus struct {
	mu          sync.Mutex
	listeners   map[*rosterListener]struct{}
	chats       map[chatAddress]map[chan struct{}]struct{}
	chatWaiters int
}

func (s *Store) SubscribeRoster(machine string) (<-chan struct{}, func(), error) {
	s.roster.mu.Lock()
	defer s.roster.mu.Unlock()
	if len(s.roster.listeners)+s.roster.chatWaiters >= pa.MaxRosterSubscribers {
		return nil, nil, failure(pa.CapacityFull, "roster_subscribers")
	}
	if s.roster.listeners == nil {
		s.roster.listeners = make(map[*rosterListener]struct{})
	}
	l := &rosterListener{machine: machine, wake: make(chan struct{}, pa.MaxRosterWakeups)}
	s.roster.listeners[l] = struct{}{}
	return l.wake, func() { s.roster.mu.Lock(); delete(s.roster.listeners, l); s.roster.mu.Unlock() }, nil
}

func (s *Store) SubscribeChat(key pa.BotKey, conversation string) (<-chan struct{}, func(), error) {
	s.roster.mu.Lock()
	defer s.roster.mu.Unlock()
	if len(s.roster.listeners)+s.roster.chatWaiters >= pa.MaxRosterSubscribers {
		return nil, nil, failure(pa.CapacityFull, "roster_subscribers")
	}
	address := chatAddress{key, conversation}
	if s.roster.chats == nil {
		s.roster.chats = make(map[chatAddress]map[chan struct{}]struct{})
	}
	waiters := s.roster.chats[address]
	if waiters == nil {
		waiters = make(map[chan struct{}]struct{})
		s.roster.chats[address] = waiters
	}
	wake := make(chan struct{}, pa.MaxRosterWakeups)
	waiters[wake] = struct{}{}
	s.roster.chatWaiters++
	return wake, func() {
		s.roster.mu.Lock()
		defer s.roster.mu.Unlock()
		if _, exists := waiters[wake]; !exists {
			return
		}
		delete(waiters, wake)
		s.roster.chatWaiters--
		if len(waiters) == 0 {
			delete(s.roster.chats, address)
		}
	}, nil
}

func (s *Store) rosterCommitted(machine string, changes map[chatAddress]struct{}) {
	s.roster.mu.Lock()
	defer s.roster.mu.Unlock()
	for address := range changes {
		for wake := range s.roster.chats[address] {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}
	for l := range s.roster.listeners {
		if l.machine != machine {
			continue
		}
		select {
		case l.wake <- struct{}{}:
		default:
			// A wake-up is already pending. The feed reads every change after
			// its durable cursor, so that one wake-up covers this commit too.
		}
	}
}

// This minimal journal survives aggregate/event deletion. It contains no
// conversation content, but remains private to authorized roster projections.
func appendRosterChange(ctx context.Context, tx *sql.Tx, a aggregate, removed bool) error {
	if a.BackgroundOwner != nil {
		return nil
	}
	project, err := json.Marshal(a.Bot.Project)
	if err != nil {
		return err
	}
	if err = replaceRosterChange(ctx, tx, a.Bot.Key); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO project_assistant_roster_changes(machine,bot,project,conversation,generation,binding,removed) VALUES(?,?,?,?,?,?,?)`, a.Bot.Key.MachineID, a.Bot.Key.BotID, string(project), a.Bot.ConversationID, a.Conversation.Generation, a.Conversation.BindingID, removed)
	return err
}

func (s *Store) commitRoster(ctx context.Context, tx *sql.Tx, machine string) error {
	if err := tx.Commit(); err != nil {
		return err
	}
	var changes map[chatAddress]struct{}
	if pending, ok := ctx.Value(chatChangesKey{}).(*map[chatAddress]struct{}); ok {
		changes = *pending
	}
	s.rosterCommitted(machine, changes)
	return nil
}
