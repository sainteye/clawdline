package dispatchsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

// NoteChildConversation records the conversation the child's tab holds the
// first time a reading binds one. Scheduled runs need it for resume; every
// task needs it so a finished task cannot rename a later conversation in a
// reused terminal.
func (b *Service) NoteChildConversation(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record) brokerstate.Record {
	if r.ChildTerminalID == "" || r.ChildConversationID != "" || r.State.Terminal() {
		return r
	}
	s, ok := rd.Session(r.ChildTerminalID)
	if !ok || !s.IsAssistant() || s.ConversationID == "" {
		return r
	}
	if s.Assistant != "" && string(s.Assistant) != r.Assistant {
		return r
	}
	id := s.ConversationID
	updated, err := b.tasks.Mutate(ctx, r.ID, "task.child.conversation", func(t *brokerstate.Record) error {
		if t.ChildConversationID != "" || t.State.Terminal() || t.ChildTerminalID != r.ChildTerminalID {
			return brokerstate.ErrUnchanged
		}
		t.ChildConversationID = id
		return nil
	})
	if err != nil || updated.ID == "" {
		return r
	}
	return updated
}
