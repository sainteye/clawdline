package projectassistant

import (
	"strings"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestRuntimeOptionsHaveNoSilentDefaults(t *testing.T) {
	if _, err := NewRuntime(RuntimeOptions{}); pa.Code(err) != pa.Invalid {
		t.Fatal(err)
	}
	f := newRuntimeFixture(t)
	o := f.r.o
	o.Limits.MaxBots = 0
	if _, err := NewRuntime(o); pa.Code(err) != pa.Invalid {
		t.Fatal(err)
	}
}

func TestQuoteScopeProvenanceAndBoundsFailClosed(t *testing.T) {
	f := newRuntimeFixture(t)
	fence := pa.Fence{Key: f.key, Project: f.scope, ConversationID: "chat", BindingID: "old", Generation: 1}
	message := pa.Message{ID: "quote", Fence: fence, TurnID: "source", Text: "quoted text", Kind: pa.AssistantMessage}
	turn := pa.Turn{ID: "source", Fence: fence, MessageID: "original-user", State: pa.TurnSucceeded, MemoryRevision: 1}
	for _, test := range []struct {
		name   string
		change func(*Export, *pa.MemoryRevision)
		code   pa.ErrorCode
	}{
		{"missing", func(e *Export, _ *pa.MemoryRevision) { e.Messages = nil }, pa.NotFound},
		{"foreign_bot", func(e *Export, _ *pa.MemoryRevision) { e.Messages[0].Fence.Key.BotID = "other" }, pa.ScopeDenied},
		{"foreign_conversation", func(e *Export, _ *pa.MemoryRevision) { e.Messages[0].Fence.ConversationID = "other" }, pa.ScopeDenied},
		{"missing_source", func(e *Export, _ *pa.MemoryRevision) { e.Turns = nil }, pa.ContextStale},
		{"foreign_source", func(e *Export, _ *pa.MemoryRevision) { e.Turns[0].Fence.ConversationID = "other" }, pa.ScopeDenied},
		{"forgotten_id", func(_ *Export, m *pa.MemoryRevision) { m.ForgottenSourceIDs = []string{"quote"} }, pa.ContextStale},
		{"forgotten_source", func(_ *Export, m *pa.MemoryRevision) { m.ForgottenSourceIDs = []string{"original-user"} }, pa.ContextStale},
		{"old_revision", func(_ *Export, m *pa.MemoryRevision) { m.Revision = 2; m.ForgottenThrough = 2 }, pa.ContextStale},
		{"unknown_revision", func(e *Export, m *pa.MemoryRevision) { e.Turns[0].MemoryRevision = 0; m.ForgottenThrough = 1 }, pa.ContextStale},
		{"unknown_turn", func(e *Export, m *pa.MemoryRevision) { e.Turns[0].State = pa.TurnUnknown; m.ForgottenThrough = 1 }, pa.ContextStale},
		{"too_long", func(e *Export, _ *pa.MemoryRevision) {
			e.Messages[0].Text = strings.Repeat("x", pa.MaxUserMessageBytes+1)
		}, pa.CapacityFull},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := Export{Messages: []pa.Message{message}, Turns: []pa.Turn{turn}}
			memory := f.memory.current
			test.change(&e, &memory)
			if _, err := resolvePromptQuote(e, "quote", fence, memory); pa.Code(err) != test.code {
				t.Fatalf("wanted %s got %v", test.code, err)
			}
		})
	}
}

func TestArtifactQuoteCarriesStableIdentityAndCurrentTitle(t *testing.T) {
	f := newRuntimeFixture(t)
	fence := pa.Fence{Key: f.key, Project: f.scope, ConversationID: "chat", BindingID: "old", Generation: 1}
	m := pa.Message{ID: "artifact-card", Fence: fence, TurnID: "author", Kind: pa.AssistantMessage, Text: "Old report",
		Output: &pa.Output{ID: "version-one", ArtifactID: "report-stable", Name: "Old report"}}
	next := m
	next.ID = "latest-card"
	next.Output = &pa.Output{ID: "version-two", ArtifactID: "report-stable", Name: "Latest report"}
	x := Export{Messages: []pa.Message{m, next},
		Turns:          []pa.Turn{{ID: "author", Fence: fence, MessageID: "original-user", State: pa.TurnSucceeded, MemoryRevision: 1}},
		ArtifactTitles: map[string]pa.ArtifactDisplayTitle{"report-stable": {Title: "Renamed report", OutputID: "version-two"}},
	}
	quote, err := resolvePromptQuote(x, m.ID, fence, f.memory.current)
	if err != nil || quote.MessageID != m.ID || !strings.Contains(quote.Text, "Renamed report") ||
		!strings.Contains(quote.Text, "report-stable") || strings.Contains(quote.Text, "Old report") {
		t.Fatalf("quote=%+v err=%v", quote, err)
	}
}

// A note the hidden worker posted while handling another Bot's request has no
// turn in this Bot's chat; quoting it was refused as pa_context_stale.
func TestQuotingATurnlessPeerNoteOrdersItAgainstTheForget(t *testing.T) {
	f := newRuntimeFixture(t)
	fence := pa.Fence{Key: f.key, Project: f.scope, ConversationID: "chat", BindingID: "old", Generation: 1}
	note := pa.Message{ID: "peer-note-x-1", Fence: fence, Kind: pa.AssistantMessage, Text: "I could not edit the charter.", PeerExchangeID: "x"}
	created := pa.Event{Seq: 20, Kind: pa.MessageCreated, Message: &note}
	forget := func(seq, through int64) pa.Event {
		return pa.Event{Seq: seq, Kind: pa.MemoryChanged, Memory: &pa.MemoryRevision{Revision: through, ForgottenThrough: through}}
	}
	for _, test := range []struct {
		name   string
		events []pa.Event
		change func(*pa.MemoryRevision)
		code   pa.ErrorCode
	}{
		{"nothing_forgotten", []pa.Event{created}, func(*pa.MemoryRevision) {}, ""},
		{"written_after_forget", []pa.Event{forget(10, 2), created}, func(m *pa.MemoryRevision) { m.Revision, m.ForgottenThrough = 2, 2 }, ""},
		{"written_before_forget", []pa.Event{created, forget(30, 2)}, func(m *pa.MemoryRevision) { m.Revision, m.ForgottenThrough = 2, 2 }, pa.ContextStale},
		{"forget_event_missing", []pa.Event{created}, func(m *pa.MemoryRevision) { m.Revision, m.ForgottenThrough = 2, 2 }, pa.ContextStale},
		{"creation_event_missing", nil, func(*pa.MemoryRevision) {}, pa.ContextStale},
		{"forgotten_id", []pa.Event{created}, func(m *pa.MemoryRevision) { m.ForgottenSourceIDs = []string{note.ID} }, pa.ContextStale},
	} {
		t.Run(test.name, func(t *testing.T) {
			memory := f.memory.current
			test.change(&memory)
			quote, err := resolvePromptQuote(Export{Messages: []pa.Message{note}, Events: test.events}, note.ID, fence, memory)
			if pa.Code(err) != test.code {
				t.Fatalf("wanted %q got %v", test.code, err)
			}
			if test.code == "" && (quote == nil || quote.Text != note.Text) {
				t.Fatalf("quote=%+v", quote)
			}
		})
	}
}

func TestQuotingASteeredTurnUsesJoinedTurnProvenance(t *testing.T) {
	f := newRuntimeFixture(t)
	started := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	preRestartFence := pa.Fence{Key: f.key, Project: f.scope, ConversationID: "chat", BindingID: "pre-restart", Generation: 1}
	fence := pa.Fence{Key: f.key, Project: f.scope, ConversationID: "chat", BindingID: "current", Generation: 2}
	host := pa.Turn{ID: "host", Fence: fence, MessageID: "host-user", State: pa.TurnSucceeded, MemoryRevision: 3, StartedAt: &started}
	steered := pa.Turn{ID: "steered", Fence: fence, MessageID: "steered-user", State: pa.TurnSucceeded, MemoryRevision: 0, JoinedTurnID: host.ID}
	msg := pa.Message{ID: "steered-user", Fence: fence, TurnID: steered.ID, Text: "follow-up direction", Kind: pa.UserMessage}
	for _, test := range []struct {
		name   string
		change func(*Export, *pa.MemoryRevision)
		code   pa.ErrorCode
	}{
		{"post_forget_joined", func(_ *Export, m *pa.MemoryRevision) { m.Revision, m.ForgottenThrough = 4, 3 }, ""},
		{"pre_forget_joined", func(_ *Export, m *pa.MemoryRevision) { m.Revision, m.ForgottenThrough = 4, 4 }, pa.ContextStale},
		{"restarted_host_across_forget", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[0].RestartAttempts = 1
			e.Turns[0].RestartFrom = preRestartFence
			e.Turns[0].MemoryRevision = 4
			e.Bindings = []pa.ExecutionBinding{{Fence: preRestartFence, Agent: pa.Codex, MemoryRevision: 1}}
			m.Revision, m.ForgottenThrough = 4, 2
		}, pa.ContextStale},
		{"restarted_host_after_forget", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[0].RestartAttempts = 1
			e.Turns[0].RestartFrom = preRestartFence
			e.Turns[0].MemoryRevision = 4
			e.Bindings = []pa.ExecutionBinding{{Fence: preRestartFence, Agent: pa.Codex, MemoryRevision: 3}}
			m.Revision, m.ForgottenThrough = 4, 2
		}, ""},
		{"restarted_host_missing_binding", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[0].RestartAttempts = 1
			e.Turns[0].RestartFrom = preRestartFence
			e.Turns[0].MemoryRevision = 4
			m.Revision, m.ForgottenThrough = 4, 2
		}, pa.ContextStale},
		{"restarted_host_over_max_attempts", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[0].RestartAttempts = 2
			e.Turns[0].RestartFrom = preRestartFence
			e.Bindings = []pa.ExecutionBinding{{Fence: preRestartFence, Agent: pa.Codex, MemoryRevision: 3}}
			m.Revision, m.ForgottenThrough = 4, 2
		}, pa.ContextStale},
		{"synthetic_stale_nonzero_source_revision", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[1].MemoryRevision = 1
			m.Revision, m.ForgottenThrough = 4, 2
		}, pa.ContextStale},
		{"synthetic_unsettled_source", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[1].State = pa.TurnQueued
			m.Revision, m.ForgottenThrough = 4, 2
		}, pa.ContextStale},
		{"synthetic_unstarted_host", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[0].StartedAt = nil
			m.Revision, m.ForgottenThrough = 4, 2
		}, pa.ContextStale},
		{"synthetic_compact_host", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[0].Origin = pa.CompactOrigin
			m.Revision, m.ForgottenThrough = 4, 2
		}, pa.ContextStale},
		{"host_unknown_after_forget", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[0].State = pa.TurnUnknown
			m.Revision, m.ForgottenThrough = 4, 3
		}, pa.ContextStale},
		{"host_acknowledged_unknown_after_forget", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[0].State = pa.TurnFailed
			e.Turns[0].Failure = &pa.Failure{Code: pa.ExecutionEffectUnknown}
			m.Revision, m.ForgottenThrough = 4, 3
		}, pa.ContextStale},
		{"host_zero_revision_after_forget", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[0].MemoryRevision = 0
			m.Revision, m.ForgottenThrough = 4, 3
		}, pa.ContextStale},
		{"host_future_revision", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[0].MemoryRevision = 5
			m.Revision, m.ForgottenThrough = 4, 3
		}, pa.ContextStale},
		{"forgotten_steered_message", func(_ *Export, m *pa.MemoryRevision) {
			m.Revision, m.ForgottenThrough = 4, 3
			m.ForgottenSourceIDs = []string{msg.ID}
		}, pa.ContextStale},
		{"forgotten_host_turn", func(_ *Export, m *pa.MemoryRevision) {
			m.Revision, m.ForgottenThrough = 4, 3
			m.ForgottenSourceIDs = []string{host.ID}
		}, pa.ContextStale},
		{"forgotten_host_input", func(_ *Export, m *pa.MemoryRevision) {
			m.Revision, m.ForgottenThrough = 4, 3
			m.ForgottenSourceIDs = []string{host.MessageID}
		}, pa.ContextStale},
		{"missing_host_turn", func(e *Export, m *pa.MemoryRevision) {
			e.Turns = []pa.Turn{steered}
			m.Revision, m.ForgottenThrough = 4, 3
		}, pa.ContextStale},
		{"self_joined_turn", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[1].JoinedTurnID = steered.ID
			m.Revision, m.ForgottenThrough = 4, 3
		}, pa.ContextStale},
		{"chained_joined_turn", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[0].JoinedTurnID = "earlier"
			m.Revision, m.ForgottenThrough = 4, 3
		}, pa.ContextStale},
		{"foreign_host_conversation", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[0].Fence.ConversationID = "other"
			m.Revision, m.ForgottenThrough = 4, 3
		}, pa.ScopeDenied},
		{"room_host_turn", func(e *Export, m *pa.MemoryRevision) {
			e.Turns[0].Room = &pa.RoomTicket{Group: pa.BotKey{MachineID: "machine", BotID: "group"}, Member: f.key, Epoch: 1}
			m.Revision, m.ForgottenThrough = 4, 3
		}, pa.ScopeDenied},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := Export{Messages: []pa.Message{msg}, Turns: []pa.Turn{host, steered}}
			memory := f.memory.current
			test.change(&e, &memory)
			quote, err := resolvePromptQuote(e, msg.ID, fence, memory)
			if pa.Code(err) != test.code {
				t.Fatalf("wanted %q got %v", test.code, err)
			}
			if test.code == "" && (quote == nil || quote.Text != msg.Text) {
				t.Fatalf("quote=%+v", quote)
			}
		})
	}
}
