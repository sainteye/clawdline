package orchestrator

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// A Bot closes a Root it opened through message_work close, naming the
// Root Assignment id its work link carries. The close goes through the
// audited closer once; a repeat reads the closure receipt.
func TestBotClosesARootItOpened(t *testing.T) {
	b, ctx, q, _ := assistantRootFixture(t)
	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || a.Executor == nil {
		t.Fatalf("open = %+v %v", a, err)
	}
	calls := 0
	testBotHost(b).OnCloseBotRoot = func(ctx context.Context, got model.RootAssignment) error {
		calls++
		if got.ID != a.ID {
			t.Errorf("closer got %s, want %s", got.ID, a.ID)
		}
		sess := session.Session{ID: got.Executor.TerminalID, Backend: session.Backend(got.Executor.Backend),
			Assistant: session.Assistant(got.Assistant), ConversationID: rootConversation}
		return b.Beat.RecordRootClosure(ctx, got.ID, sess, "close", false)
	}
	for _, round := range []int{0, 1} {
		link, err := b.AssistantCloseWork(ctx, q.Actor, a.ID, round)
		if err != nil {
			t.Fatalf("close = %v", err)
		}
		if link.TaskID != a.ID || link.State != pa.WorkUnknown || link.FinishedAt.IsZero() {
			t.Fatalf("closed Root link = %+v", link)
		}
	}
	if calls != 1 {
		t.Fatalf("closer ran %d times, want once", calls)
	}
}

// Another Bot conversation's Root is not this Bot's to close, and an audit
// that finds unfinished work keeps the Root open with a typed refusal.
func TestBotRootCloseIsOwnedAndNeverForced(t *testing.T) {
	b, ctx, q, _ := assistantRootFixture(t)
	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || a.Executor == nil {
		t.Fatalf("open = %+v %v", a, err)
	}
	calls := 0
	testBotHost(b).OnCloseBotRoot = func(context.Context, model.RootAssignment) error {
		calls++
		return &botsvc.BotRootCloseRefusal{Code: "close_blocked"}
	}
	if _, err := b.AssistantCloseWork(ctx, q.Actor, a.ID, 1); pa.Code(err) != pa.ReadOnly {
		t.Fatalf("blocked close = %v, want read only", err)
	}
	stored, err := b.Coordination.RootAssignmentByID(ctx, a.ID)
	if err != nil || stored.Closure != nil {
		t.Fatalf("a blocked close recorded a closure: %+v %v", stored.Closure, err)
	}
	if _, err := b.Coordination.UpdateAssignment(ctx, a.ID, "test.other_owner", func(x *model.RootAssignment) {
		x.BotOwner.Fence.Project.ProjectID = "another-project"
	}); err != nil {
		t.Fatal(err)
	}
	calls = 0
	if _, err := b.AssistantCloseWork(ctx, q.Actor, a.ID, 1); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("another Project's Root = %v, want scope denied", err)
	}
	if calls != 0 {
		t.Fatalf("closer ran for a Root this Bot does not own")
	}
}

func TestBotCloseResolvesMissingRootWithoutClosingAnotherSession(t *testing.T) {
	for _, tc := range []struct {
		name      string
		present   bool
		blocked   bool
		delivered bool
	}{
		{name: "owned executor absent"},
		{name: "delivered executor absent", delivered: true},
		{name: "terminal present but cannot be matched to Root", present: true},
		{name: "owned provider cannot confirm absence", blocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, ctx, q, _ := assistantRootFixture(t)
			a, _, err := b.DispatchAssistantRoot(ctx, q)
			if err != nil || a.Executor == nil {
				t.Fatalf("open = %+v %v", a, err)
			}
			a, err = b.Coordination.UpdateAssignment(ctx, a.ID, "test.owned_executor", func(a *model.RootAssignment) {
				a.Executor.TerminalID = "owned:acp:synthetic-root"
				a.Executor.Backend = string(session.BackendOwned)
				a.Assistant = string(session.AssistantAntigravity)
				if tc.delivered {
					a.BotOwner.DeliveredAt = a.BriefedAt
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			testBotHost(b).OnCloseBotRoot = func(context.Context, model.RootAssignment) error {
				return &botsvc.BotRootCloseRefusal{Code: "session_not_found"}
			}
			b.testSessions().OnWithAbsentOwnedRoot = func(_ context.Context, assistant session.Assistant, terminal string, record func() error) error {
				if string(assistant) != a.Assistant || terminal != a.Executor.TerminalID {
					t.Errorf("unexpected owned terminal %s for %s", terminal, assistant)
				}
				if tc.blocked {
					return nil
				}
				return record()
			}
			b.Beat.Reading = func(context.Context) session.Inventory {
				inv := session.Inventory{ObservedAt: time.Unix(a.BriefedAt+1, 0), Sources: map[string]bool{"owned": true}}
				if tc.present {
					inv.Sessions = []session.Session{{ID: a.Executor.TerminalID, Backend: session.BackendOwned, State: session.StateUnknown}}
				}
				return inv
			}
			link, err := b.AssistantCloseWork(ctx, q.Actor, a.ID, 0)
			stored, readErr := b.Coordination.RootAssignmentByID(ctx, a.ID)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tc.present || tc.blocked {
				if pa.Code(err) != pa.OutcomeUnknown || stored.Closure != nil {
					t.Fatalf("close without proof of absence = %+v, %v, closure %+v", link, err, stored.Closure)
				}
				return
			}
			wantState := pa.WorkUnknown
			if tc.delivered {
				wantState = pa.WorkCompleted
			}
			if err != nil || link.TaskID != a.ID || link.State != wantState || link.FinishedAt.IsZero() {
				t.Fatalf("close on a gone terminal = %+v, %v", link, err)
			}
			if stored.Closure == nil || stored.Closure.Method != "vanished" || stored.Closure.Safe || stored.Closure.Forced {
				t.Fatalf("closure = %+v", stored.Closure)
			}
		})
	}
}

func TestVanishedRootKeepsAcceptedDeliveryAndAuditedClose(t *testing.T) {
	for _, tc := range []struct {
		name        string
		reportFirst bool
	}{
		{name: "accepted report wins before its notification runs", reportFirst: true},
		{name: "disappearance wins before report and preserves later audited close"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, ctx, q, _ := assistantRootFixture(t)
			a, _, err := b.DispatchAssistantRoot(ctx, q)
			if err != nil || a.Executor == nil {
				t.Fatalf("open = %+v %v", a, err)
			}
			now := time.Unix(a.BriefedAt+2, 0)
			b.Ledger.Clock = func() time.Time { return now }
			row := session.Session{ID: a.Executor.TerminalID, Backend: session.Backend(a.Executor.Backend),
				Assistant: session.Assistant(a.Assistant), ConversationID: rootConversation}
			b.Host.Live = func(context.Context) []session.Session { return []session.Session{row} }
			rd := reading{Inventory: session.Inventory{ObservedAt: now, Sources: map[string]bool{"tmux": true}}}
			deliveries, closures := 0, 0
			bridge := testBridge(b)
			bridge.OnRootDelivered = func(context.Context, botsvc.AssistantRootDelivery) error { deliveries++; return nil }
			bridge.OnRootClosed = func(context.Context, botsvc.AssistantRootClosure) error { closures++; return nil }
			report := func() error {
				_, err := b.ReportSessionDelivery(ctx, row.ID, "A fixture delivery.")
				return err
			}
			if tc.reportFirst {
				// Simulate a deferred initial delivery attempt so the
				// disappearance check races while the delivery effect is still
				// unfinished.
				savedDelivered := bridge.OnRootDelivered
				bridge.OnRootDelivered = nil
				err := report()
				bridge.OnRootDelivered = savedDelivered
				if err != nil {
					t.Fatal(err)
				}
				if err := b.Beat.RecordVanishedBotRoot(ctx, rd, a); !errors.Is(err, errRootDeliveryPending) {
					t.Fatalf("absence during pending report = %v", err)
				}
				stored, err := b.Coordination.RootAssignmentByID(ctx, a.ID)
				if err != nil || stored.Closure != nil || deliveries != 0 || closures != 0 {
					t.Fatalf("pending report prematurely settled: closure=%+v, deliveries=%d, closes=%d, err=%v", stored.Closure, deliveries, closures, err)
				}
				effects, err := testSQLite(b.Ledger.Store).Tasks.Outbox.Effects(ctx, botsvc.EffectAssistantRootDelivered, a.ID)
				if err != nil || len(effects) != 1 || (effects[0].State != ledger.EffectPending && effects[0].State != ledger.EffectStarted) {
					t.Fatalf("report effects = %+v, %v", effects, err)
				}
				b.RunRecorded(ctx, []int64{effects[0].ID})
				stored, err = b.Coordination.RootAssignmentByID(ctx, a.ID)
				if err != nil || stored.BotOwner.DeliveredAt == 0 || deliveries != 1 || closures != 0 {
					t.Fatalf("accepted delivery did not settle: report=%+v, deliveries=%d, closes=%d, err=%v", stored.BotOwner, deliveries, closures, err)
				}
				return
			}

			if err := b.Beat.RecordVanishedBotRoot(ctx, rd, a); err != nil {
				t.Fatal(err)
			}
			var refusal model.Refusal
			if err := report(); !errors.As(err, &refusal) || refusal.Code != "session_not_found" {
				t.Fatalf("late report = %v, want session_not_found", err)
			}
			if count, err := testSQLite(b.Ledger.Store).EventCount(ctx, "session.delivered"); err != nil || count != 0 {
				t.Fatalf("late report recorded %d delivery events, %v", count, err)
			}
			if err := b.Beat.RecordRootClosure(ctx, a.ID, row, "close", false); err != nil {
				t.Fatal(err)
			}
			stored, err := b.Coordination.RootAssignmentByID(ctx, a.ID)
			if err != nil || stored.Closure == nil || !stored.Closure.Safe || stored.Closure.Method != "close" || stored.Closure.ConversationID != row.ConversationID {
				t.Fatalf("audited close did not replace absence: closure=%+v, err=%v", stored.Closure, err)
			}
			if err := report(); !errors.As(err, &refusal) || refusal.Code != "session_not_found" {
				t.Fatalf("late report after the audited close = %v, want session_not_found", err)
			}
			if count, err := testSQLite(b.Ledger.Store).EventCount(ctx, "root_assignment.closed"); err != nil || count != 1 || closures != 1 {
				t.Fatalf("close replay wrote %d closure events and %d Bot effects, %v", count, closures, err)
			}
		})
	}
}

func TestBotRootCloseReturnsTheReceiptFromAnotherCloser(t *testing.T) {
	b, ctx, q, _ := assistantRootFixture(t)
	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || a.Executor == nil {
		t.Fatalf("open = %+v %v", a, err)
	}
	testBotHost(b).OnCloseBotRoot = func(ctx context.Context, got model.RootAssignment) error {
		row := session.Session{ID: got.Executor.TerminalID, Backend: session.Backend(got.Executor.Backend), Assistant: session.Assistant(got.Assistant)}
		if err := b.Beat.RecordRootClosure(ctx, got.ID, row, "close", false); err != nil {
			t.Fatal(err)
		}
		return errors.New("the terminal is already gone")
	}
	link, err := b.AssistantCloseWork(ctx, q.Actor, a.ID, 0)
	if err != nil || link.TaskID != a.ID || link.FinishedAt.IsZero() {
		t.Fatalf("concurrent close = %+v, %v", link, err)
	}
}

func TestRootExecutorMatchesOwnedACPAfterRestartAndSavedHistory(t *testing.T) {
	opened := time.Unix(1_796_437_827, 0)
	briefed := opened.Add(2 * time.Second)
	owned := model.RootAssignment{
		ID:        "e3333333-3333-4333-8333-000000000002",
		Assistant: string(session.AssistantAntigravity),
		Executor:  &openedSession{TerminalID: "owned:acp:synthetic-acp-close", Backend: string(session.BackendOwned), OpenedAt: opened.Unix()},
		BriefedAt: briefed.Unix(),
		BotOwner:  &model.RootBotOwner{},
	}
	respawned := session.Session{
		ID: owned.Executor.TerminalID, Backend: session.BackendOwned, Assistant: session.AssistantAntigravity,
		ConversationID: "conv-acp-synthetic-1", PID: 27170, ExpectedStart: opened.Add(30 * time.Minute),
	}
	b := New(Config{
		Host: brokerstate.SessionHost{
			Processes: testProcessPort(),
		},
	})
	if !botsvc.RootExecutorMatchesWithProcessStart(owned, respawned, b.Host.ProcessStartTime) {
		t.Fatal("restarted owned:acp: Root should match its assignment")
	}
	if !botsvc.MatchesRootDelivery(owned, respawned, opened.Add(31*time.Minute).Unix()) {
		t.Fatal("restarted owned:acp: Root delivery should match its assignment")
	}
	resting := session.Session{
		ID: owned.Executor.TerminalID, Backend: session.BackendOwned, Assistant: session.AssistantAntigravity,
		ConversationID: "conv-acp-synthetic-1", PID: 0,
	}
	if !botsvc.RootExecutorMatchesWithProcessStart(owned, resting, b.Host.ProcessStartTime) {
		t.Fatal("resting saved owned:acp: Root (PID 0) should match its assignment")
	}
	tooOld := respawned
	tooOld.ExpectedStart = opened.Add(-time.Minute)
	if botsvc.RootExecutorMatchesWithProcessStart(owned, tooOld, b.Host.ProcessStartTime) {
		t.Fatal("owned:acp: process started before launch must not match")
	}
	unmatched := session.Session{ID: owned.Executor.TerminalID, Backend: session.BackendOwned, State: session.StateUnknown}
	if botsvc.RootExecutorMatchesWithProcessStart(owned, unmatched, b.Host.ProcessStartTime) {
		t.Fatal("owned:acp: row without assistant/conversation must not match")
	}

	tmux := model.RootAssignment{
		ID:        "tmux-root-1",
		Assistant: string(session.AssistantCodex),
		Executor:  &openedSession{TerminalID: "%42", Backend: string(session.BackendTmux), OpenedAt: opened.Unix()},
		BriefedAt: briefed.Unix(),
		BotOwner:  &model.RootBotOwner{},
	}
	reusedPane := session.Session{
		ID: "%42", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		ConversationID: "conv-reused", PID: 4242, ExpectedStart: opened.Add(30 * time.Minute),
	}
	if botsvc.RootExecutorMatchesWithProcessStart(tmux, reusedPane, b.Host.ProcessStartTime) {
		t.Fatal("reused tmux pane started after briefing window must not match")
	}
}

func TestBotCancelCanCloseAReportedRootAfterAuditedCloseRefuses(t *testing.T) {
	b, ctx, q, _ := assistantRootFixture(t)
	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	a, err = b.Coordination.UpdateAssignment(ctx, a.ID, "test.delivery", func(a *model.RootAssignment) {
		a.BotOwner.DeliveredAt = a.BriefedAt
		a.BotOwner.DeliveryID = "delivery"
	})
	if err != nil {
		t.Fatal(err)
	}
	host := testBotHost(b)
	host.OnCloseBotRoot = func(context.Context, model.RootAssignment) error {
		return &botsvc.BotRootCloseRefusal{Code: "close_blocked", Field: "work_report_keep"}
	}
	cancelled := 0
	host.OnCancelBotRoot = func(context.Context, model.RootAssignment, string) error {
		cancelled++
		return nil
	}
	if _, err := b.AssistantCloseWork(ctx, q.Actor, a.ID, 0); pa.Code(err) != pa.ReadOnly {
		t.Fatalf("close refusal = %v", err)
	}
	for range 2 {
		link, err := b.AssistantCancelWork(ctx, q.Actor, a.ID, "End the completed Session.", "")
		if err != nil || link.State != pa.WorkCompleted || link.RootReportID != "delivery" {
			t.Fatalf("cancel after refused close = %+v, %v", link, err)
		}
	}
	stored, err := b.Coordination.RootAssignmentByID(ctx, a.ID)
	if err != nil || stored.Closure == nil || stored.Closure.Method != "cancelled" || cancelled != 1 {
		t.Fatalf("close receipt = %+v, calls = %d, err = %v", stored.Closure, cancelled, err)
	}
}
