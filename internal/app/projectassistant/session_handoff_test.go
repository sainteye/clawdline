package projectassistant

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func continuationFixture() (Export, pa.Turn, pa.ContextSnapshot) {
	x, turn, filtered := handoffFixture()
	turn.MessageID = "current-input"
	old := x.Messages[0].Fence
	x.Messages = []pa.Message{
		{ID: "topic", TurnID: "prior", Fence: old, Seq: 1, Kind: pa.UserMessage, Text: "Research https://example.invalid/topic-alpha"},
		{ID: "answer", TurnID: "prior", Fence: old, Seq: 2, Kind: pa.AssistantMessage, Text: "Banner: 1600 by 900; violet mountains"},
		{ID: turn.MessageID, TurnID: turn.ID, Fence: turn.Fence, Seq: 3, Kind: pa.UserMessage, Text: "Please start"},
	}
	x.Turns = []pa.Turn{{ID: "prior", MessageID: "topic", Fence: old, State: pa.TurnSucceeded, MemoryRevision: 2, Origin: pa.UserOrigin}, turn}
	x.Bindings = []pa.ExecutionBinding{{Fence: old, Agent: pa.Codex}}
	return x, turn, filtered
}

func TestFreshContinuationProvenanceAndForget(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Export, *pa.ContextSnapshot)
		want   int
		code   pa.ErrorCode
	}{
		{name: "own main chat", want: 2},
		{name: "routine", mutate: func(x *Export, _ *pa.ContextSnapshot) { x.Turns[0].RoutineRunID = "routine" }},
		{name: "routine slot", mutate: func(x *Export, _ *pa.ContextSnapshot) { x.Bindings[0].SessionSlot = "routine" }},
		{name: "bot exchange", mutate: func(x *Export, _ *pa.ContextSnapshot) {
			x.Turns[0].Origin = pa.BotRequestOrigin
			x.Turns[0].ExchangeID = "exchange"
		}},
		{name: "host notice", mutate: func(x *Export, _ *pa.ContextSnapshot) { x.Turns[0].Origin = pa.HostNoticeOrigin }},
		{name: "work and notice", mutate: func(x *Export, _ *pa.ContextSnapshot) {
			x.Messages[0].Kind = pa.WorkMessage
			x.Messages[1].Kind = pa.NoticeMessage
		}},
		{name: "queued", mutate: func(x *Export, _ *pa.ContextSnapshot) { x.Turns[0].State = pa.TurnQueued }},
		{name: "unknown human only", mutate: func(x *Export, _ *pa.ContextSnapshot) { x.Turns[0].State = pa.TurnUnknown }, want: 1},
		{name: "acknowledged unknown human only", mutate: func(x *Export, _ *pa.ContextSnapshot) {
			x.Turns[0].State = pa.TurnFailed
			x.Turns[0].Failure = &pa.Failure{Code: pa.ExecutionEffectUnknown}
		}, want: 1},
		{name: "unknown after forget", mutate: func(x *Export, m *pa.ContextSnapshot) {
			x.Turns[0].State = pa.TurnUnknown
			m.Memory.ForgottenThrough = 1
		}},
		{name: "future", mutate: func(x *Export, _ *pa.ContextSnapshot) { x.Turns[0].MemoryRevision = 3 }},
		{name: "before forget", mutate: func(x *Export, m *pa.ContextSnapshot) { x.Turns[0].MemoryRevision = 1; m.Memory.ForgottenThrough = 2 }},
		{name: "forgotten input", mutate: func(_ *Export, m *pa.ContextSnapshot) { m.Memory.ForgottenSourceIDs = []string{"topic"} }},
		{name: "forgotten turn", mutate: func(_ *Export, m *pa.ContextSnapshot) { m.Memory.ForgottenSourceIDs = []string{"prior"} }},
		{name: "forgotten reply", mutate: func(_ *Export, m *pa.ContextSnapshot) { m.Memory.ForgottenSourceIDs = []string{"answer"} }, want: 1},
		{name: "ambiguous message", mutate: func(x *Export, _ *pa.ContextSnapshot) { x.Messages = append(x.Messages, x.Messages[0]) }, code: pa.Invalid},
		{name: "ambiguous turn", mutate: func(x *Export, _ *pa.ContextSnapshot) { x.Turns = append(x.Turns, x.Turns[0]) }, code: pa.Invalid},
		{name: "foreign machine", mutate: func(x *Export, _ *pa.ContextSnapshot) { x.Messages[0].Fence.Key.MachineID = "foreign" }, code: pa.ScopeDenied},
		{name: "foreign bot", mutate: func(x *Export, _ *pa.ContextSnapshot) { x.Turns[0].Fence.Key.BotID = "foreign" }, code: pa.ScopeDenied},
		{name: "foreign canonical project", mutate: func(x *Export, _ *pa.ContextSnapshot) { x.Messages[0].Fence.Project.CanonicalID = "foreign" }, code: pa.ScopeDenied},
		{name: "foreign conversation", mutate: func(x *Export, _ *pa.ContextSnapshot) { x.Messages[0].Fence.ConversationID = "foreign" }, code: pa.ScopeDenied},
		{name: "foreign agent", mutate: func(x *Export, _ *pa.ContextSnapshot) { x.Bindings[0].Agent = "foreign" }, code: pa.ScopeDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x, turn, filtered := continuationFixture()
			if tc.mutate != nil {
				tc.mutate(&x, &filtered)
			}
			h, err := newSessionHandoff(x, turn, filtered)
			if pa.Code(err) != tc.code {
				t.Fatalf("error=%v want=%s", err, tc.code)
			}
			if err != nil {
				return
			}
			if len(h.Continuation) != tc.want {
				t.Fatalf("quotes=%+v want=%d", h.Continuation, tc.want)
			}
			if _, err = h.Opening(turn, filtered); err != nil {
				t.Fatal(err)
			}
			if len(h.Continuation) > 0 && strings.Contains(tc.name, "unknown") && h.Continuation[0].State != pa.TurnUnknown {
				t.Fatal("unknown became successful")
			}
		})
	}
}

func TestFreshContinuationSteeredTurnProvenanceAndForget(t *testing.T) {
	started := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	steeredFixture := func() (Export, pa.Turn, pa.ContextSnapshot) {
		x, turn, filtered := continuationFixture()
		old := x.Messages[0].Fence
		x.Turns[0].StartedAt = &started
		steered := pa.Turn{ID: "steered", MessageID: "follow-up", Fence: old, State: pa.TurnSucceeded, MemoryRevision: 0, Origin: pa.UserOrigin, JoinedTurnID: "prior"}
		x.Turns = []pa.Turn{x.Turns[0], steered, turn}
		x.Messages = []pa.Message{
			x.Messages[0],
			{ID: "follow-up", TurnID: steered.ID, Fence: old, Seq: 2, Kind: pa.UserMessage, Text: "Steered clarification"},
			{ID: "answer", TurnID: "prior", Fence: old, Seq: 3, Kind: pa.AssistantMessage, Text: "Banner: 1600 by 900; violet mountains"},
			{ID: turn.MessageID, TurnID: turn.ID, Fence: turn.Fence, Seq: 4, Kind: pa.UserMessage, Text: "Please start"},
		}
		return x, turn, filtered
	}

	t.Run("post_forget_steered_message_survives_opening", func(t *testing.T) {
		x, turn, filtered := steeredFixture()
		filtered.Memory.ForgottenThrough = 2
		h, err := newSessionHandoff(x, turn, filtered)
		if err != nil {
			t.Fatal(err)
		}
		if len(h.Continuation) != 3 {
			t.Fatalf("continuation=%+v, want 3 messages including steered follow-up", h.Continuation)
		}
		if h.Continuation[1].MessageID != "follow-up" || h.Continuation[1].MemoryRevision != 2 {
			t.Fatalf("steered continuation=%+v, want follow-up at revision 2", h.Continuation[1])
		}
		if _, err = h.Opening(turn, filtered); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("restarted_host_across_forget_omits_pre_forget_steer", func(t *testing.T) {
		x, turn, filtered := steeredFixture()
		preRestart := x.Messages[0].Fence
		postRestart := preRestart
		postRestart.BindingID = "post-restart"
		postRestart.Generation = 2
		x.Turns[0].Fence = postRestart
		x.Turns[0].MemoryRevision = 2
		x.Turns[0].RestartAttempts = 1
		x.Turns[0].RestartFrom = preRestart
		x.Bindings = []pa.ExecutionBinding{
			{Fence: preRestart, Agent: pa.Codex, MemoryRevision: 1},
			{Fence: postRestart, Agent: pa.Codex, MemoryRevision: 2},
		}
		filtered.Memory.ForgottenThrough = 2
		h, err := newSessionHandoff(x, turn, filtered)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range h.Continuation {
			if q.MessageID == "follow-up" {
				t.Fatalf("pre-forget steered follow-up leaked across restart+forget: %+v", h.Continuation)
			}
		}
	})

	t.Run("restarted_host_after_forget_keeps_steered_message", func(t *testing.T) {
		x, turn, filtered := steeredFixture()
		preRestart := x.Messages[0].Fence
		postRestart := preRestart
		postRestart.BindingID = "post-restart"
		postRestart.Generation = 2
		x.Turns[0].Fence = postRestart
		x.Turns[0].MemoryRevision = 2
		x.Turns[0].RestartAttempts = 1
		x.Turns[0].RestartFrom = preRestart
		x.Bindings = []pa.ExecutionBinding{
			{Fence: preRestart, Agent: pa.Codex, MemoryRevision: 2},
			{Fence: postRestart, Agent: pa.Codex, MemoryRevision: 2},
		}
		filtered.Memory.ForgottenThrough = 2
		h, err := newSessionHandoff(x, turn, filtered)
		if err != nil {
			t.Fatal(err)
		}
		if len(h.Continuation) != 3 || h.Continuation[1].MessageID != "follow-up" || h.Continuation[1].MemoryRevision != 2 {
			t.Fatalf("continuation=%+v, want steered follow-up preserved at rev 2", h.Continuation)
		}
		if _, err = h.Opening(turn, filtered); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("pre_forget_steered_message_omitted", func(t *testing.T) {
		x, turn, filtered := steeredFixture()
		x.Turns[0].MemoryRevision = 1
		filtered.Memory.ForgottenThrough = 2
		h, err := newSessionHandoff(x, turn, filtered)
		if err != nil {
			t.Fatal(err)
		}
		if len(h.Continuation) != 0 {
			t.Fatalf("continuation=%+v, want 0", h.Continuation)
		}
	})

	t.Run("host_unknown_propagates_to_steered_state", func(t *testing.T) {
		x, turn, filtered := steeredFixture()
		x.Turns[0].State = pa.TurnUnknown
		h, err := newSessionHandoff(x, turn, filtered)
		if err != nil {
			t.Fatal(err)
		}
		if len(h.Continuation) != 2 || h.Continuation[1].MessageID != "follow-up" || h.Continuation[1].State != pa.TurnUnknown {
			t.Fatalf("continuation=%+v, want host and steered marked unknown", h.Continuation)
		}
		if _, err = h.Opening(turn, filtered); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("host_unknown_after_forget_omits_steered", func(t *testing.T) {
		x, turn, filtered := steeredFixture()
		x.Turns[0].State = pa.TurnUnknown
		filtered.Memory.ForgottenThrough = 1
		h, err := newSessionHandoff(x, turn, filtered)
		if err != nil {
			t.Fatal(err)
		}
		if len(h.Continuation) != 0 {
			t.Fatalf("continuation=%+v, want 0", h.Continuation)
		}
	})

	t.Run("forgotten_host_omits_steered", func(t *testing.T) {
		x, turn, filtered := steeredFixture()
		filtered.Memory.ForgottenSourceIDs = []string{"prior"}
		h, err := newSessionHandoff(x, turn, filtered)
		if err != nil {
			t.Fatal(err)
		}
		if len(h.Continuation) != 0 {
			t.Fatalf("continuation=%+v, want 0", h.Continuation)
		}
	})

	t.Run("resumed_session_seen_uses_steer_execution_binding_not_admission_fence", func(t *testing.T) {
		x, turn, filtered := steeredFixture()
		fenceA := x.Messages[0].Fence
		fenceB := fenceA
		fenceB.BindingID = "session-b"
		fenceB.Generation = 2
		bindingA := pa.ExecutionBinding{Fence: fenceA, Agent: pa.Codex, NativeSessionID: "native-a", MemoryRevision: 2}
		bindingB := pa.ExecutionBinding{Fence: fenceB, Agent: pa.Codex, NativeSessionID: "native-b", MemoryRevision: 2}
		turnA := pa.Turn{ID: "turn-a", MessageID: "msg-a", Fence: fenceA, State: pa.TurnSucceeded, MemoryRevision: 2, Origin: pa.UserOrigin, StartedAt: &started}
		turnB := pa.Turn{ID: "turn-b", MessageID: "msg-b", Fence: fenceB, State: pa.TurnSucceeded, MemoryRevision: 2, Origin: pa.UserOrigin, StartedAt: &started}
		// Admitted under session A's fence, but actually steered into session B's turn.
		steeredIntoB := pa.Turn{ID: "steered-b", MessageID: "msg-steered", Fence: fenceA, State: pa.TurnSucceeded, MemoryRevision: 0, Origin: pa.UserOrigin, JoinedTurnID: turnB.ID}
		x.Bindings = []pa.ExecutionBinding{bindingA, bindingB}
		x.Turns = []pa.Turn{turnA, turnB, steeredIntoB, turn}
		x.Messages = []pa.Message{
			{ID: "msg-a", TurnID: turnA.ID, Fence: fenceA, Seq: 1, Kind: pa.UserMessage, Text: "In A"},
			{ID: "msg-b", TurnID: turnB.ID, Fence: fenceB, Seq: 2, Kind: pa.UserMessage, Text: "In B"},
			{ID: "msg-steered", TurnID: steeredIntoB.ID, Fence: fenceA, Seq: 3, Kind: pa.UserMessage, Text: "Steered into B"},
			{ID: turn.MessageID, TurnID: turn.ID, Fence: turn.Fence, Seq: 4, Kind: pa.UserMessage, Text: "Resume A"},
		}
		if got := resumedSessionSeen(x, turn, bindingA); got != 1 {
			t.Fatalf("resumedSessionSeen(A) = %d, want 1 (must not advance watermark from steer into B)", got)
		}
		if got := resumedSessionSeen(x, turn, bindingB); got != 3 {
			t.Fatalf("resumedSessionSeen(B) = %d, want 3 (B executed the steer)", got)
		}
		catchUp, err := resumedChatCatchUp(x, turn, bindingA, filtered.Memory)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(catchUp, "Steered into B") {
			t.Fatalf("resumedChatCatchUp(A) missing steered message from B: %s", catchUp)
		}
	})
}

func TestFreshContinuationIsBoundedAndFinalSnapshotChecked(t *testing.T) {
	x, turn, filtered := continuationFixture()
	old := x.Messages[0].Fence
	x.Messages = nil
	x.Turns = nil
	for i := 0; i < capacity.MaximumBotContinuationMessages+2; i++ {
		id := fmt.Sprintf("message-%d", i)
		tid := fmt.Sprintf("turn-%d", i)
		x.Messages = append(x.Messages, pa.Message{ID: id, TurnID: tid, Fence: old, Seq: int64(i + 1), Kind: pa.UserMessage, Text: strings.Repeat("字", capacity.MaximumBotContinuationQuoteBytes)})
		x.Turns = append(x.Turns, pa.Turn{ID: tid, MessageID: id, Fence: old, State: pa.TurnSucceeded, MemoryRevision: 2})
	}
	x.Messages = append(x.Messages, pa.Message{ID: turn.MessageID, TurnID: turn.ID, Fence: turn.Fence, Seq: 100, Kind: pa.UserMessage, Text: "Now"})
	h, err := newSessionHandoff(x, turn, filtered)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Continuation) != capacity.MaximumBotContinuationMessages || h.Continuation[0].MessageID != "message-2" {
		t.Fatal("recent bound lost", h.Continuation)
	}
	for _, q := range h.Continuation {
		if !utf8.ValidString(q.Text) || len(q.Text) > capacity.MaximumBotContinuationQuoteBytes || !q.Truncated {
			t.Fatal("quote bound or UTF-8 lost", q)
		}
	}
	h.Continuation[0].Text = "forged"
	if _, err = h.Opening(turn, filtered); pa.Code(err) != pa.ContextStale {
		t.Fatal("mutated quote admitted", err)
	}
	x, turn, filtered = continuationFixture()
	h, err = newSessionHandoff(x, turn, filtered)
	if err != nil {
		t.Fatal(err)
	}
	filtered.Memory.ForgottenSourceIDs = []string{"topic"}
	if _, err = h.Opening(turn, filtered); pa.Code(err) != pa.ContextStale {
		t.Fatal("post-capture forget admitted", err)
	}
}

func handoffFixture() (Export, pa.Turn, pa.ContextSnapshot) {
	key := pa.BotKey{MachineID: "machine", BotID: "bot"}
	project := pa.ProjectScope{MachineID: key.MachineID, ProjectID: "project", CanonicalID: "canonical", Kind: pa.RepositoryProject}
	old := pa.Fence{Key: key, Project: project, ConversationID: "chat", BindingID: "old", Generation: 1}
	current := old
	current.BindingID = "fresh"
	current.Generation = 2
	turn := pa.Turn{ID: "current", Fence: current, State: pa.TurnRunning, MemoryRevision: 2, Instructions: pa.InstructionSnapshot{Revision: 3, RoleSnapshotRef: "role@3", Text: "Captured instructions"}}
	memory := pa.MemoryRevision{Key: key, Project: project, Revision: 2}
	filtered := pa.ContextSnapshot{Memory: memory, ProvenanceComplete: true, Text: "Verified summary", Sources: []pa.MemorySource{{ID: "summary-source", Key: key, Project: project, Revision: 1, Kind: "human"}}}
	x := Export{Bot: pa.Bot{Key: key, Project: project, ConversationID: "chat", Agent: pa.Codex}, Conversation: pa.Conversation{Key: key, ID: "chat", LastMessageSeq: 9}, Messages: []pa.Message{{ID: "bookmark", Seq: 9, Fence: old, Text: "Readable transcript must not enter new model context"}}, Turns: []pa.Turn{{ID: "current", Fence: old, State: pa.TurnQueued}, {ID: "pending", Fence: old, State: pa.TurnQueued}, {ID: "complete", Fence: old, State: pa.TurnSucceeded}}, WorkLinks: []pa.WorkLink{{ID: "uncertain-work", Fence: old, TaskID: "task-1", State: pa.WorkUnknown}, {ID: "completed-work", Fence: old, TaskID: "task-2", State: pa.WorkCompleted}}}
	return x, turn, filtered
}

func TestFreshSessionHandoffCarriesFilteredSummaryIdentityAndBookmarks(t *testing.T) {
	x, turn, filtered := handoffFixture()
	h, err := newSessionHandoff(x, turn, filtered)
	if err != nil {
		t.Fatal(err)
	}
	if h.Identity != turn.Fence || h.Instructions != turn.Instructions || h.Bookmark != (SessionBookmark{MessageID: "bookmark", MessageSeq: 9}) {
		t.Fatal("handoff lost captured identity, role or history bookmark", h)
	}
	if len(h.Unfinished) != 2 || h.Unfinished[0].ID != "pending" || h.Unfinished[1].State != "unknown" {
		t.Fatal("unfinished state changed", h.Unfinished)
	}
	opening, err := h.Opening(turn, filtered)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"Verified summary", "role@3", "Captured instructions", "task-1", "bookmark"} {
		if !strings.Contains(opening, expected) {
			t.Fatal("opening omitted", expected)
		}
	}
	for _, absent := range []string{x.Messages[0].Text, "completed-work", "task-2"} {
		if strings.Contains(opening, absent) {
			t.Fatal("opening copied transcript or completed work")
		}
	}
	filtered.Sources[0].ID = "changed-after-capture"
	if h.Context.Sources[0].ID != "summary-source" {
		t.Fatal("handoff aliases mutable source receipt")
	}
}

func TestFreshSessionHandoffRejectsForeignAndStaleData(t *testing.T) {
	for _, mutate := range []func(*Export){
		func(x *Export) { x.Bot.Project.CanonicalID = "foreign" },
		func(x *Export) { x.Messages[0].Fence.Key.BotID = "foreign" },
		func(x *Export) { x.Turns[0].Fence.ConversationID = "foreign" },
		func(x *Export) { x.WorkLinks[0].Fence.Project.ProjectID = "foreign" },
	} {
		x, turn, filtered := handoffFixture()
		mutate(&x)
		if _, err := newSessionHandoff(x, turn, filtered); pa.Code(err) != pa.ScopeDenied {
			t.Fatal("foreign handoff data accepted", err)
		}
	}
	for _, mutate := range []func(*SessionHandoff){
		func(h *SessionHandoff) { h.Instructions.RoleSnapshotRef = "unreviewed-role" },
		func(h *SessionHandoff) { h.Context.Text = "Stale summary" },
		func(h *SessionHandoff) { h.Context.Memory.Revision-- },
	} {
		x, turn, filtered := handoffFixture()
		h, err := newSessionHandoff(x, turn, filtered)
		if err != nil {
			t.Fatal(err)
		}
		mutate(h)
		if _, err = h.Opening(turn, filtered); pa.Code(err) != pa.ContextStale {
			t.Fatal("stale opening accepted", err)
		}
	}
	x, turn, filtered := handoffFixture()
	h, err := newSessionHandoff(x, turn, filtered)
	if err != nil {
		t.Fatal(err)
	}
	filtered.ProvenanceComplete = false
	if _, err = h.Opening(turn, filtered); pa.Code(err) != pa.ContextStale {
		t.Fatal("final unchecked context accepted", err)
	}
	x, turn, filtered = handoffFixture()
	filtered.Memory.ForgottenThrough = 2
	filtered.Memory.ForgottenSourceIDs = []string{"summary-source"}
	if _, err := newSessionHandoff(x, turn, filtered); pa.Code(err) != pa.ContextStale {
		t.Fatal("forgotten summary re-entered fresh context", err)
	}
}

func TestFreshContinuationRecapAndBoundaryProtection(t *testing.T) {
	x, turn, filtered := continuationFixture()
	old := x.Messages[0].Fence
	x.Messages = nil
	x.Turns = nil

	// Create 15 turns of Q&A (30 messages total)
	for i := 1; i <= 15; i++ {
		tid := fmt.Sprintf("turn-%d", i)
		qid := fmt.Sprintf("q-%d", i)
		aid := fmt.Sprintf("a-%d", i)
		x.Messages = append(x.Messages,
			pa.Message{ID: qid, TurnID: tid, Fence: old, Seq: int64(i*2 - 1), Kind: pa.UserMessage, Text: fmt.Sprintf("Question %d", i)},
			pa.Message{ID: aid, TurnID: tid, Fence: old, Seq: int64(i * 2), Kind: pa.AssistantMessage, Text: fmt.Sprintf("Answer %d", i)},
		)
		x.Turns = append(x.Turns, pa.Turn{ID: tid, MessageID: qid, Fence: old, State: pa.TurnSucceeded, MemoryRevision: 2})
	}
	x.Messages = append(x.Messages, pa.Message{ID: turn.MessageID, TurnID: turn.ID, Fence: turn.Fence, Seq: 100, Kind: pa.UserMessage, Text: "Current ask"})

	h, err := newSessionHandoff(x, turn, filtered)
	if err != nil {
		t.Fatal(err)
	}

	if h.Recap == nil {
		t.Fatal("expected non-nil recap when earlier turns are omitted")
	}
	if h.Recap.OmittedTurns <= 0 || h.Recap.OmittedMessages <= 0 {
		t.Fatalf("expected positive omitted count, got %+v", h.Recap)
	}
	if !strings.Contains(h.Recap.Summary, "omitted") {
		t.Fatalf("recap summary missing expected text: %s", h.Recap.Summary)
	}

	// Boundary protection: every assistant message must have its user question present
	for _, c := range h.Continuation {
		if c.Kind == pa.AssistantMessage {
			foundInput := false
			for _, other := range h.Continuation {
				if other.MessageID == c.InputID {
					foundInput = true
					break
				}
			}
			if !foundInput {
				t.Fatalf("orphan assistant message found without its question: %+v", c)
			}
		}
	}

	// Opening succeeds with valid recap
	if _, err = h.Opening(turn, filtered); err != nil {
		t.Fatalf("opening failed with valid recap: %v", err)
	}

	// Recap tamper detection
	h.Recap.OmittedTurns += 99
	if _, err = h.Opening(turn, filtered); pa.Code(err) != pa.ContextStale {
		t.Fatalf("expected context stale on tampered recap, got %v", err)
	}
}

func TestFreshContinuationKeepsPictureOnlyHistory(t *testing.T) {
	for _, agent := range []pa.Agent{pa.ClaudeCode, pa.Codex} {
		t.Run(string(agent), func(t *testing.T) {
			x, turn, filtered := continuationFixture()
			x.Messages[0].Text = ""
			x.Messages[0].Attachments = []pa.Attachment{{ID: strings.Repeat("a", 64), Bytes: 1, MediaType: "image/png"}}
			h, err := newSessionHandoffForAgent(x, turn, filtered, agent)
			if err != nil {
				t.Fatal(err)
			}
			if len(h.Continuation) != 2 || h.Continuation[0].Text != "[Image attachment / 圖片附件]" ||
				h.Continuation[1].Text != x.Messages[1].Text {
				t.Fatalf("picture-only input and its reply did not survive: %+v", h.Continuation)
			}
			opening, err := h.Opening(turn, filtered)
			if err != nil || strings.Contains(opening, x.Messages[0].Attachments[0].ID) {
				t.Fatalf("unexpected picture data in opening: %v", err)
			}
		})
	}
}

func TestFreshMainPeerRequestAndReplyCarryMainChatContinuation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Export, *pa.Turn)
		want   int
	}{
		{
			name: "main peer request carries recent main chat",
			mutate: func(x *Export, turn *pa.Turn) {
				turn.Origin = pa.BotRequestOrigin
				turn.ExchangeID = "ex-1"
				turn.MainPeerRequest = true
				turn.Hops = 1
				x.Messages[2].Kind = pa.NoticeMessage
			},
			want: 2,
		},
		{
			name: "bot reply carries recent main chat",
			mutate: func(_ *Export, turn *pa.Turn) {
				turn.Origin = pa.BotReplyOrigin
				turn.ExchangeID = "ex-1"
				turn.Hops = 1
			},
			want: 2,
		},
		{
			name: "main peer request after manual NewSession clears pre-reset chat",
			mutate: func(x *Export, turn *pa.Turn) {
				turn.Origin = pa.BotRequestOrigin
				turn.ExchangeID = "ex-1"
				turn.MainPeerRequest = true
				turn.Hops = 1
				x.Conversation.SessionResetAfter = 2
			},
			want: 0,
		},
		{
			name: "room turn stays isolated from main chat",
			mutate: func(_ *Export, turn *pa.Turn) {
				turn.Room = &pa.RoomTicket{Group: pa.BotKey{MachineID: "machine", BotID: "g1"}, ThroughSeq: 1}
			},
			want: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x, turn, filtered := continuationFixture()
			tc.mutate(&x, &turn)
			h, err := newSessionHandoff(x, turn, filtered)
			if err != nil {
				t.Fatal(err)
			}
			if len(h.Continuation) != tc.want {
				t.Fatalf("continuation=%+v want=%d", h.Continuation, tc.want)
			}
			if _, err = h.Opening(turn, filtered); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFreshContinuationIncludesVisibleNonUserAssistantReplies(t *testing.T) {
	x, turn, filtered := handoffFixture()
	turn.MessageID = "current-input"
	mainFence := x.Messages[0].Fence
	routineFence := mainFence
	routineFence.BindingID = "routine-binding"
	routineFence.Generation = 2
	followUpFence := mainFence
	followUpFence.BindingID = "followup-binding"
	followUpFence.Generation = 3
	noticeFence := mainFence
	noticeFence.BindingID = "notice-binding"
	noticeFence.Generation = 4
	replyFence := mainFence
	replyFence.BindingID = "reply-binding"
	replyFence.Generation = 5
	leadFence := mainFence
	leadFence.BindingID = "lead-binding"
	leadFence.Generation = 6
	roomFence := mainFence
	roomFence.BindingID = "room-binding"
	roomFence.Generation = 7
	badSlotFence := mainFence
	badSlotFence.BindingID = "bad-slot-binding"
	badSlotFence.Generation = 8
	peerReqFence := mainFence
	peerReqFence.BindingID = "peer-req-binding"
	peerReqFence.Generation = 9
	turn.Fence.Generation = 10

	x.Bindings = []pa.ExecutionBinding{
		{Fence: routineFence, Agent: pa.ClaudeCode, SessionSlot: "routine-run-1", NativeSessionID: "routine-sid"},
		{Fence: followUpFence, Agent: pa.ClaudeCode, NativeSessionID: "main-sid"},
		{Fence: noticeFence, Agent: pa.ClaudeCode, NativeSessionID: "main-sid"},
		{Fence: replyFence, Agent: pa.ClaudeCode, NativeSessionID: "main-sid"},
		{Fence: leadFence, Agent: pa.ClaudeCode, NativeSessionID: "main-sid"},
		{Fence: roomFence, Agent: pa.ClaudeCode, NativeSessionID: "main-sid"},
		{Fence: badSlotFence, Agent: pa.ClaudeCode, SessionSlot: "routine-other", NativeSessionID: "bad-sid"},
		{Fence: peerReqFence, Agent: pa.ClaudeCode, NativeSessionID: "main-sid"},
	}
	x.Turns = []pa.Turn{
		{ID: "t-routine", RoutineRunID: "run-1", Fence: routineFence, MessageID: "n-routine", State: pa.TurnSucceeded, MemoryRevision: 2},
		{ID: "t-followup", RoutineRunID: "run-2", Fence: followUpFence, MessageID: "n-followup", State: pa.TurnSucceeded, MemoryRevision: 2},
		{ID: "t-notice", Origin: pa.HostNoticeOrigin, Fence: noticeFence, MessageID: "n-notice", State: pa.TurnSucceeded, MemoryRevision: 2},
		{ID: "t-reply", Origin: pa.BotReplyOrigin, ExchangeID: "ex-1", Hops: 1, Fence: replyFence, MessageID: "n-reply", State: pa.TurnSucceeded, MemoryRevision: 2},
		{ID: "t-lead", Origin: pa.LeadCallOrigin, Fence: leadFence, MessageID: "n-lead", State: pa.TurnSucceeded, MemoryRevision: 2},
		{ID: "t-room", Origin: pa.HostNoticeOrigin, Fence: roomFence, MessageID: "n-room", State: pa.TurnSucceeded, MemoryRevision: 2, Room: &pa.RoomTicket{Group: pa.BotKey{MachineID: "machine", BotID: "g1"}, ThroughSeq: 1}},
		{ID: "t-bad-slot", RoutineRunID: "run-3", Fence: badSlotFence, MessageID: "n-bad-slot", State: pa.TurnSucceeded, MemoryRevision: 2},
		{ID: "t-peer-req", Origin: pa.BotRequestOrigin, ExchangeID: "ex-2", Hops: 1, Fence: peerReqFence, MessageID: "n-peer-req", State: pa.TurnSucceeded, MemoryRevision: 2},
		turn,
	}
	x.Messages = []pa.Message{
		{ID: "n-routine", TurnID: "t-routine", Fence: routineFence, Seq: 1, Kind: pa.NoticeMessage, Text: "每週流程量測報表"},
		{ID: "a-routine", TurnID: "t-routine", Fence: routineFence, Seq: 2, Kind: pa.AssistantMessage, Text: "clawdline metrics work 還沒上線"},
		{ID: "a-routine-quiet", TurnID: "t-routine", Fence: routineFence, Seq: 3, Kind: pa.AssistantMessage, Text: "quiet hidden output", Output: &pa.Output{Quiet: true}},
		{ID: "n-followup", TurnID: "t-followup", Fence: followUpFence, Seq: 4, Kind: pa.NoticeMessage, Text: "稍後追蹤"},
		{ID: "a-followup", TurnID: "t-followup", Fence: followUpFence, Seq: 5, Kind: pa.AssistantMessage, Text: "追蹤結果已完成"},
		{ID: "n-notice", TurnID: "t-notice", Fence: noticeFence, Seq: 6, Kind: pa.NoticeMessage, Text: "Work completion report"},
		{ID: "a-notice", TurnID: "t-notice", Fence: noticeFence, Seq: 7, Kind: pa.AssistantMessage, Text: "派工都已經上線了"},
		// Real bot_reply notices carry Exchange metadata and may have empty text.
		{ID: "n-reply", TurnID: "t-reply", Fence: replyFence, Seq: 8, Kind: pa.NoticeMessage, Exchange: &pa.Exchange{ID: "ex-1"}},
		{ID: "a-reply", TurnID: "t-reply", Fence: replyFence, Seq: 9, Kind: pa.AssistantMessage, Text: "對方 Bot 回報已確認"},
		{ID: "n-lead", TurnID: "t-lead", Fence: leadFence, Seq: 10, Kind: pa.NoticeMessage, Text: "Lead greeting"},
		{ID: "a-lead", TurnID: "t-lead", Fence: leadFence, Seq: 11, Kind: pa.AssistantMessage, Text: "大總管已接手"},
		{ID: "n-room", TurnID: "t-room", Fence: roomFence, Seq: 12, Kind: pa.NoticeMessage, Text: "Room turn"},
		{ID: "a-room", TurnID: "t-room", Fence: roomFence, Seq: 13, Kind: pa.AssistantMessage, Text: "Room-only reply must not leak"},
		{ID: "n-bad-slot", TurnID: "t-bad-slot", Fence: badSlotFence, Seq: 14, Kind: pa.NoticeMessage, Text: "Mismatched slot"},
		{ID: "a-bad-slot", TurnID: "t-bad-slot", Fence: badSlotFence, Seq: 15, Kind: pa.AssistantMessage, Text: "Mismatched slot reply must not enter"},
		{ID: "n-peer-req", TurnID: "t-peer-req", Fence: peerReqFence, Seq: 16, Kind: pa.NoticeMessage, Text: "Peer request"},
		{ID: "a-peer-req", TurnID: "t-peer-req", Fence: peerReqFence, Seq: 17, Kind: pa.AssistantMessage, Text: "Peer request reply must not enter"},
		{ID: turn.MessageID, TurnID: turn.ID, Fence: turn.Fence, Seq: 18, Kind: pa.UserMessage, Text: "為什麼指令還沒上線？"},
	}

	h, err := newSessionHandoff(x, turn, filtered)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		id     string
		source string
		label  string
	}{
		{"a-routine", "routine", "每週流程量測報表"},
		{"a-followup", "routine", "稍後追蹤"},
		{"a-notice", "host_notice", ""},
		{"a-reply", "bot_reply", ""},
		{"a-lead", "lead_call", ""},
	}
	if len(h.Continuation) != len(want) {
		t.Fatalf("got %d continuation entries (%+v), want %d", len(h.Continuation), h.Continuation, len(want))
	}
	for i, w := range want {
		got := h.Continuation[i]
		if got.MessageID != w.id || got.Source != w.source || got.Label != w.label || got.Kind != pa.AssistantMessage {
			t.Fatalf("entry[%d] = %+v, want id=%q source=%q label=%q", i, got, w.id, w.source, w.label)
		}
	}
	opening, err := h.Opening(turn, filtered)
	if err != nil {
		t.Fatal(err)
	}
	for _, absent := range []string{"quiet hidden output", "Room-only reply", "Mismatched slot reply", "Peer request reply"} {
		if strings.Contains(opening, absent) {
			t.Fatalf("opening leaked excluded message %q: %s", absent, opening)
		}
	}

	// Forgetting either the routine notice or the reply removes the entry.
	filteredForgotten := filtered
	filteredForgotten.Memory.ForgottenSourceIDs = []string{"n-routine"}
	hForgotten, err := newSessionHandoff(x, turn, filteredForgotten)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range hForgotten.Continuation {
		if q.MessageID == "a-routine" {
			t.Fatalf("forgotten routine notice still allowed reply: %+v", q)
		}
	}
}

func TestResumedChatCatchUpDeliversIsolatedRoutineOnceAndRespectsBoundaries(t *testing.T) {
	x, turn, filtered := handoffFixture()
	main1 := x.Messages[0].Fence
	routine1 := main1
	routine1.BindingID = "routine-1"
	routine1.Generation = 2
	compact1 := main1
	compact1.BindingID = "compact-1"
	compact1.Generation = 3
	unknown1 := main1
	unknown1.BindingID = "unknown-1"
	unknown1.Generation = 4
	turn.Fence.BindingID = "main-2"
	turn.Fence.Generation = 5
	turn.MessageID = "u2"

	resumed := pa.ExecutionBinding{Fence: turn.Fence, Agent: pa.ClaudeCode, NativeSessionID: "main-sid"}
	x.Bindings = []pa.ExecutionBinding{
		{Fence: main1, Agent: pa.ClaudeCode, NativeSessionID: "main-sid"},
		{Fence: routine1, Agent: pa.ClaudeCode, SessionSlot: "routine-run-1", NativeSessionID: "routine-sid"},
		{Fence: compact1, Agent: pa.ClaudeCode, NativeSessionID: "main-sid"},
		{Fence: unknown1, Agent: pa.ClaudeCode, NativeSessionID: "main-sid"},
	}
	x.Turns = []pa.Turn{
		{ID: "t-main-1", Origin: pa.UserOrigin, Fence: main1, MessageID: "u1", State: pa.TurnSucceeded, MemoryRevision: 2},
		{ID: "t-routine-1", RoutineRunID: "run-1", Fence: routine1, MessageID: "n-routine-1", State: pa.TurnSucceeded, MemoryRevision: 2},
		{ID: "t-compact-1", Origin: pa.CompactOrigin, Fence: compact1, MessageID: "n-compact-1", State: pa.TurnSucceeded, MemoryRevision: 2},
		{ID: "t-unknown-1", Origin: pa.UserOrigin, Fence: unknown1, MessageID: "u-unknown", State: pa.TurnUnknown, MemoryRevision: 2},
		turn,
	}
	x.Messages = []pa.Message{
		{ID: "u1", TurnID: "t-main-1", Fence: main1, Seq: 1, Kind: pa.UserMessage, Text: "早安"},
		{ID: "a1", TurnID: "t-main-1", Fence: main1, Seq: 2, Kind: pa.AssistantMessage, Text: "早安，有什麼需要幫忙？"},
		{ID: "n-routine-1", TurnID: "t-routine-1", Fence: routine1, Seq: 3, Kind: pa.NoticeMessage, Text: "每週流程量測報表"},
		{ID: "a-routine-1", TurnID: "t-routine-1", Fence: routine1, Seq: 4, Kind: pa.AssistantMessage, Text: "clawdline metrics work 還沒上線"},
		{ID: "n-compact-1", TurnID: "t-compact-1", Fence: compact1, Seq: 5, Kind: pa.NoticeMessage, Text: "Compact"},
		{ID: "u-unknown", TurnID: "t-unknown-1", Fence: unknown1, Seq: 6, Kind: pa.UserMessage, Text: "中斷中的本機輸入不應混入 catch-up"},
		{ID: "u2", TurnID: turn.ID, Fence: turn.Fence, Seq: 7, Kind: pa.UserMessage, Text: "為什麼指令還沒上線？"},
	}

	// Compact must not advance seenSeq, and the resumed session's own unknown
	// turn must not be quoted as an outside-session message.
	catchUp, err := resumedChatCatchUp(x, turn, resumed, filtered.Memory)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(catchUp, "Quoted historical output only") || !strings.Contains(catchUp, "clawdline metrics work 還沒上線") || !strings.Contains(catchUp, "每週流程量測報表") {
		t.Fatalf("expected isolated routine catch-up, got: %q", catchUp)
	}
	if strings.Contains(catchUp, "早安") || strings.Contains(catchUp, "中斷中的本機輸入") {
		t.Fatalf("catch-up leaked same-session messages: %q", catchUp)
	}

	// After a manual NewSession reset past the routine, nothing leaks.
	xReset := x
	xReset.Conversation.SessionResetAfter = 4
	if got, err := resumedChatCatchUp(xReset, turn, resumed, filtered.Memory); err != nil || got != "" {
		t.Fatalf("catch-up crossed SessionResetAfter: got=%q err=%v", got, err)
	}

	// After forgetting through revision 3, revision-2 routine output is excluded.
	memForgot := filtered.Memory
	memForgot.Revision = 3
	memForgot.ForgottenThrough = 3
	if got, err := resumedChatCatchUp(x, turn, resumed, memForgot); err != nil || got != "" {
		t.Fatalf("catch-up leaked forgotten routine output: got=%q err=%v", got, err)
	}

	// Once turn u2 succeeds on main-sid, a subsequent turn u3 receives no duplicate catch-up.
	main2 := turn.Fence
	turn3 := turn
	turn3.ID = "turn-3"
	turn3.MessageID = "u3"
	turn3.Fence.BindingID = "main-3"
	turn3.Fence.Generation = 6
	x.Bindings = append(x.Bindings, pa.ExecutionBinding{Fence: main2, Agent: pa.ClaudeCode, NativeSessionID: "main-sid"})
	x.Turns[len(x.Turns)-1].State = pa.TurnSucceeded
	x.Turns = append(x.Turns, turn3)
	x.Messages = append(x.Messages,
		pa.Message{ID: "a2", TurnID: turn.ID, Fence: main2, Seq: 8, Kind: pa.AssistantMessage, Text: "我來查一下"},
		pa.Message{ID: "u3", TurnID: turn3.ID, Fence: turn3.Fence, Seq: 9, Kind: pa.UserMessage, Text: "查得怎樣？"},
	)
	resumedNext := pa.ExecutionBinding{Fence: turn3.Fence, Agent: pa.ClaudeCode, NativeSessionID: "main-sid"}
	if got, err := resumedChatCatchUp(x, turn3, resumedNext, filtered.Memory); err != nil || got != "" {
		t.Fatalf("subsequent resumed turn repeated already-seen catch-up: got=%q err=%v", got, err)
	}
}
