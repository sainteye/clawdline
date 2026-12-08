package sessionfeatures

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestRotationReminderDoesNotReopenAnExistingHandoff(t *testing.T) {
	for _, tc := range []struct {
		state   string
		attempt int64
		offer   bool
	}{
		{brokerstate.HandoffOpening, 0, false}, {brokerstate.HandoffDelivered, 1, false},
		{brokerstate.HandoffSpawnFailed, 0, true}, {brokerstate.HandoffSpawnFailed, 1, false},
	} {
		t.Run(tc.state+time.Unix(tc.attempt, 0).String(), func(t *testing.T) {
			item := session.Session{ID: "%19", Assistant: session.AssistantCodex, ConversationID: "10000000-0000-4000-8000-000000000001"}
			s, _ := testService(t)
			ctx := context.Background()
			if s.RotationInfo(ctx, item) == nil {
				t.Fatal("new source should offer a reminder")
			}
			h := brokerstate.Handoff{ID: dispatchsvc.NewUUID(), State: tc.state, FromSession: item.ConversationID, FromTerm: item.ID, Milestone: true, TypeAttemptedAt: tc.attempt}
			body, _ := json.Marshal(h)
			if err := proposalstore.NewHandover(s.runtime.Store.DB()).CreateOpened(ctx, ledger.TableHandoffs, ledger.Opened{ID: h.ID, State: h.State, Record: body, CreatedAt: time.Now(), UpdatedAt: time.Now()}, nil); err != nil {
				t.Fatal(err)
			}
			if got := s.RotationInfo(ctx, item) != nil; got != tc.offer {
				t.Fatalf("offer=%v want %v", got, tc.offer)
			}
			other := item
			other.ConversationID = "10000000-0000-4000-8000-000000000002"
			if s.RotationInfo(ctx, other) == nil {
				t.Fatal("another conversation inherited the handoff")
			}
		})
	}
}
