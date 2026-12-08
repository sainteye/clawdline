package projectassistanthost

import (
	"context"
	"fmt"
	"testing"
	"time"

	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// The host's tick dreams a Bot whose person said enough, once, through the
// same chat the Bot answers in; a second tick the same day does nothing.
func TestHostDreamsABotOnceADayFromItsOwnChat(t *testing.T) {
	f := newHostFixture(t)
	calls := 0
	f.o.Lead.Dream = func(_ context.Context, agent pa.Agent, system, material, schema string) ([]byte, error) {
		calls++
		return []byte(`{"add":[{"text":"Allergic to peanuts","quote":"I am allergic to peanuts","message":"m1"}],"update":[],"review":[],"append":[],"move_out":[]}`), nil
	}
	f.start(t)
	f.enable(t)
	b := f.create(t, "dreamer")
	s, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	var native *fixtureSession
	for i, text := range []string{"I am allergic to peanuts, please remember.", "My daughter Mia starts school in December.",
		"I moved to Taichung last week from Taipei.", "Keep replies short and lead with the answer.", "My partner Jordan cooks every Friday night."} {
		_, c, _, err := s.Get(context.Background(), b.Key)
		if err != nil {
			t.Fatal(err)
		}
		fence := pa.Fence{Key: b.Key, Project: b.Project, ConversationID: c.ID, BindingID: c.BindingID, Generation: c.Generation}
		if _, err = s.Send(context.Background(), pa.Command{Key: b.Key, Operation: pa.SendOperation, IdempotencyKey: fmt.Sprintf("m%d", i)}, pa.SendMessage{Fence: fence, Text: text}); err != nil {
			t.Fatal(err)
		}
		fixtureReceive(t, f.p.sent)
		// A turn may reuse the open native session or open a new one.
		select {
		case native = <-f.p.sessions:
		default:
		}
		if native == nil {
			t.Fatal("no native session")
		}
		native.reply <- app.PromptResult{FinalText: "Noted."}
		fixtureEventually(t, func() bool { return f.h.Usage().ActiveActors == 0 })
	}
	fixtureEventually(t, func() bool {
		pending, err := f.h.store.PendingTurns(context.Background(), b.Key)
		return err == nil && len(pending) == 0
	})
	// An hour later the chat is quiet.
	later := time.Now().Add(time.Hour)
	f.h.o.Clock = func() time.Time { return later }
	f.h.dreamAll(context.Background())
	f.h.dreamAll(context.Background())
	if calls != 1 {
		t.Fatal("one dream a day", calls)
	}
	_, live, _, err := featurestore.NewDreamStore(f.h.store).DreamMemory(context.Background(), b.Key)
	if err != nil || len(live) != 1 || live[0].Text != "Allergic to peanuts" {
		t.Fatal(live, err)
	}
}
