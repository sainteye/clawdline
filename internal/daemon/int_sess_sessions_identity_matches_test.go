package daemon

import (
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestIntSessAnUnboundPeerDoesNotMakeAnExactlyBoundSessionAmbiguous(t *testing.T) {
	bound := session.Session{ID: "bound", Assistant: session.AssistantCodex,
		ConversationID: "conversation-a", Binding: session.BindingOpenFile}
	unbound := session.Session{ID: "unbound", Assistant: session.AssistantCodex,
		Binding: session.BindingUnreadable}

	got := intSessAmbiguities(t, bound, unbound)
	if got[bound.ID] {
		t.Fatalf("an exact open-file binding ambiguity=%v", got[bound.ID])
	}
	if got[unbound.ID] {
		t.Fatalf("the unbound row ambiguity=%v; its separate unbound evidence should decide it", got[unbound.ID])
	}
}

func TestIntSessTwoRowsNamingOneConversationRemainAmbiguous(t *testing.T) {
	items := []session.Session{
		{ID: "first", Assistant: session.AssistantCodex, ConversationID: "same", Binding: session.BindingOpenFile},
		{ID: "second", Assistant: session.AssistantCodex, ConversationID: "same", Binding: session.BindingCommandLine},
	}

	got := intSessAmbiguities(t, items...)
	if !got["first"] || !got["second"] {
		t.Fatalf("duplicate exact bindings: want both ambiguous, got %+v", got)
	}
}

func intSessAmbiguities(t *testing.T, items ...session.Session) map[string]bool {
	t.Helper()
	s := intSessNew(t)
	snapshot := sessionsPayloadFrom(s, t.Context(), session.Inventory{Sessions: items, Complete: true, ObservedAt: time.Now()})
	if len(snapshot.Sessions) != len(items) {
		t.Fatalf("incomplete fixture: %+v", snapshot)
	}
	got := map[string]bool{}
	for _, row := range snapshot.Sessions {
		for _, reason := range row.Closeability.Reasons {
			got[row.ID] = got[row.ID] || reason.Code == "session_identity_ambiguous"
		}
	}
	return got
}
