package projectassistant

import (
	"context"
	"strings"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type workReviewSnapshot struct {
	Repository
	state Export
}

func (s workReviewSnapshot) Export(context.Context, pa.BotKey) (Export, error) {
	return s.state, nil
}

func TestWorkCompletionPromptDirectsIntegrationAndCloseOut(t *testing.T) {
	child := WorkCompletionPrompt(pa.WorkLink{
		TaskID:       "task-child-1",
		Title:        "Verify duplicate work",
		State:        pa.WorkAwaitingDispatcher,
		ReportRound:  1,
		ReportStatus: "success",
	})
	for _, want := range []string{
		`message_work(task_id="task-child-1", close=true)`,
		"integrate/merge",
		"not stated",
	} {
		if !strings.Contains(child, want) {
			t.Errorf("child completion prompt missing %q:\n%s", want, child)
		}
	}

	root := WorkCompletionPrompt(pa.WorkLink{
		TaskID: "task-root-1",
		Title:  "Investigate modal flow",
		State:  pa.WorkCompleted,
	})
	for _, want := range []string{
		`message_work(task_id="task-root-1", close=true)`,
		"not stated",
		"end to end",
	} {
		if !strings.Contains(root, want) {
			t.Errorf("root completion prompt missing %q:\n%s", want, root)
		}
	}
}

func TestWorkReportNeedsIndependentProvenanceAfterForget(t *testing.T) {
	f := newRuntimeFixture(t)
	fence := pa.Fence{Key: f.key, Project: f.scope, ConversationID: "chat", BindingID: "old", Generation: 1}
	for _, tc := range []struct {
		name    string
		change  func(*Export)
		allowed bool
	}{
		{"new result", func(*Export) {}, true},
		{"earlier unrelated forget", func(x *Export) {
			prior := x.Memory
			prior.Revision, prior.ForgottenThrough = 2, 2
			prior.ForgottenSourceIDs = []string{"old"}
			x.Events = append([]pa.Event{{Kind: pa.MemoryChanged, Seq: 1, Memory: &prior}}, x.Events...)
			x.Memory.ForgottenSourceIDs = []string{"old", "note"}
		}, true},
		{"old result", func(x *Export) { x.Events[1].Seq = 1 }, false},
		{"no creation", func(x *Export) { x.Events = x.Events[:1] }, false},
		{"no forget event", func(x *Export) { x.Events = x.Events[1:] }, false},
		{"old round", func(x *Export) { x.WorkLinks[0].ReportRound++ }, false},
		{"closed", func(x *Export) { x.WorkLinks[0].ReviewEndReason = "closed" }, false},
		{"other task", func(x *Export) { x.Messages[0].Work.TaskID = "other" }, false},
		{"other conversation", func(x *Export) { x.WorkLinks[0].Fence.ConversationID = "other" }, false},
		{"peer origin", func(x *Export) { x.Turns[0].Origin = pa.BotRequestOrigin }, false},
		{"cancelled origin", func(x *Export) { x.Turns[0].State = pa.TurnCancelled }, false},
		{"unknown origin", func(x *Export) { x.Turns[0].State = pa.TurnUnknown }, false},
		{"forgotten request", func(x *Export) { x.Memory.ForgottenSourceIDs = []string{"input"} }, false},
		{"forgotten report", func(x *Export) { x.Memory.ForgottenSourceIDs = []string{"result"} }, false},
		{"forgotten task", func(x *Export) { x.Memory.ForgottenSourceIDs = []string{"task"} }, false},
		{"related memory", func(x *Export) { x.MemoryEntries[0].Sources[0].ID = "input" }, false},
		{"prior round", func(x *Export) {
			x.Messages = append(x.Messages, pa.Message{TurnID: "origin", ID: "prior"})
			x.MemoryEntries[0].Sources[0].ID = "prior"
		}, false},
		{"quoted source", func(x *Export) {
			x.Messages = append(x.Messages, pa.Message{TurnID: "origin", ID: "input", QuoteMessageID: "reference"})
			x.MemoryEntries[0].Sources[0].ID = "reference"
		}, false},
		{"foreign source", func(x *Export) { x.MemoryEntries[0].Sources[0].Key.BotID = "other" }, false},
		{"unidentified source", func(x *Export) { x.MemoryEntries = nil }, false},
		{"unstructured quote", func(x *Export) { x.Messages[0].Work = nil }, false},
		{"reminder", func(x *Export) { x.Messages[0].Work.Kind = pa.WorkEventReminder }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			memory := pa.MemoryRevision{Key: f.key, Project: f.scope, Revision: 3, ForgottenThrough: 3, ForgottenSourceIDs: []string{"note"}}
			link := pa.WorkLink{ID: "link", TaskID: "task", TurnID: "origin", Fence: fence, State: pa.WorkAwaitingDispatcher, ReportRound: 2, ResultMessageID: "result"}
			x := Export{
				Bot:          pa.Bot{Key: f.key, Project: f.scope, ConversationID: "chat"},
				Conversation: pa.Conversation{Key: f.key, ID: "chat", BindingID: "current", Generation: 2},
				Turns:        []pa.Turn{{ID: "origin", MessageID: "input", Fence: fence, Origin: pa.UserOrigin, State: pa.TurnSucceeded, MemoryRevision: 2}},
				WorkLinks:    []pa.WorkLink{link},
				Memory:       memory,
				MemoryEntries: []pa.MemoryEntry{{ID: "note", Key: f.key, Project: f.scope, Forgotten: true,
					Sources: []pa.MemorySource{{ID: "unrelated", Key: f.key, Project: f.scope, Revision: 1}}}},
				Messages: []pa.Message{{ID: "result", TurnID: "origin", Fence: fence, Kind: pa.WorkMessage, Work: pa.WorkEventFromLink(link, "Current result."), Text: "Current result."}},
			}
			x.Events = []pa.Event{{Seq: 2, Kind: pa.MemoryChanged, Memory: &x.Memory}, {Seq: 3, Kind: pa.MessageCreated, Message: &x.Messages[0]}}
			tc.change(&x)
			current := currentFence(x.Bot, x.Conversation)
			for _, started := range []bool{false, true} {
				if err := checkWorkCompletion(x, "task", "result", started); (err == nil) != tc.allowed {
					t.Fatalf("at start=%t: %v", started, err)
				}
			}
			review := pa.Turn{ID: "review", Fence: current, Origin: pa.HostNoticeOrigin, IdempotencyKey: pa.WorkCompletionPrefix + "task/report/2"}
			x.Turns = append(x.Turns, review)
			restart := pa.Turn{Fence: current, Origin: pa.HostNoticeOrigin, IdempotencyKey: pa.RestartContinuationPrefix + review.ID}
			for _, consumer := range []pa.Turn{review, restart} {
				if q, err := resolveInputQuote(x, "result", current, x.Memory, reviewQuoteKey(x, consumer)); (err == nil) != tc.allowed || tc.allowed && (q == nil || q.Text != "Current result.") {
					t.Fatalf("review quote=%+v error=%v", q, err)
				}
			}
			if tc.allowed {
				sc := steerCoordinator{o: &RuntimeOptions{Memory: &runtimeMemory{current: x.Memory}, Repository: workReviewSnapshot{state: x}}}
				message := &pa.Message{Kind: pa.NoticeMessage, QuoteMessageID: "result"}
				active := pa.Turn{Fence: current, State: pa.TurnRunning, MemoryRevision: 2}
				if _, err := sc.steeringInput(t.Context(), review, active, message); pa.Code(err) != pa.ContextStale {
					t.Fatalf("review entered the pre-forget session: %v", err)
				}
				active.MemoryRevision = x.Memory.Revision
				if in, err := sc.steeringInput(t.Context(), review, active, message); err != nil || in.Quote == nil || in.Quote.Text != "Current result." {
					t.Fatalf("filtered session did not receive the new report: %+v %v", in.Quote, err)
				}
			}
			for _, wrong := range []string{"another/report/2", "task/report/1"} {
				if _, err := resolveInputQuote(x, "result", current, x.Memory, pa.WorkCompletionPrefix+wrong); pa.Code(err) != pa.ContextStale {
					t.Fatalf("mismatched review %s: %v", wrong, err)
				}
			}
			if _, err := resolvePromptQuote(x, "result", current, x.Memory); pa.Code(err) != pa.ContextStale {
				t.Fatalf("ordinary historical quote after forgetting: %v", err)
			}
		})
	}
}
