package projectassistanthost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestPeerRootReportsAndRemindersReachOnlyItsOpeningThread(t *testing.T) {
	t.Run("new dispatch", func(t *testing.T) { peerRootReportsAndReminders(t, false) })
	t.Run("legacy dispatch with exact receipt", func(t *testing.T) { peerRootReportsAndReminders(t, true) })
}

func peerRootReportsAndReminders(t *testing.T, legacy bool) {
	ctx := t.Context()
	f := newHostFixture(t)
	b := f.rawBroker
	f.setBrokerType(func(context.Context, string, string) error { return nil })
	f.start(t)
	f.enable(t)
	opener, requester := f.create(t, "opener"), f.create(t, "requester")
	useBackgroundPeerWorker(t, f, opener.Key)
	if _, err := f.send(t, requester, "Ask the opener to dispatch work."); err != nil {
		t.Fatal(err)
	}
	asker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	x, err := asker.q.Tools.(peerWorkTools).MessageBot(ctx, pa.BotMessageRequest{
		TargetBotID: opener.Key.BotID, Text: "Please open this independent Root.", IdempotencyKey: "ask",
	})
	if err != nil {
		t.Fatal(err)
	}
	asker.reply <- app.PromptResult{FinalText: "Asked the opener."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, requester.Key, x.SourceTurnID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	f.h.tickBackgroundTasks(ctx)
	worker := fixtureReceive(t, f.p.sessions)
	request := fixtureReceive(t, f.p.sent)
	if worker.q.Bot.Key == opener.Key || request.Turn.Origin != pa.BotRequestOrigin {
		t.Fatalf("wanted a private opener, got %+v", request.Turn)
	}
	choice := pa.WithDispatchChoice(ctx, pa.DispatchChoice{Mode: pa.DispatchModeRoot})
	link, err := worker.q.Tools.(peerWorkTools).Dispatch(choice, "independent", "Integrate the reviewed change", "Land the fix.", []string{})
	if err != nil || link.Fence != request.Turn.Fence || link.TurnID != request.Turn.ID {
		t.Fatalf("Root dispatch = %+v, %v; opening turn = %+v", link, err, request.Turn)
	}
	waitHostRootBrief(t, b, link.ID)
	a, err := b.Coordination.RootAssignmentByID(ctx, link.ID)
	if err != nil {
		t.Fatal(err)
	}
	if legacy {
		// Reproduce the previously stored main-chat ownership. The exact
		// originating turn remains in the worker's dispatch receipt.
		a.BotOwner.Fence.Key, a.BotOwner.Fence.ConversationID = opener.Key, opener.ConversationID
		a.BotOwner.TurnID = app.PeerDispatchNoticePrefix + a.RequestID
		if _, err = b.Ledger.Store.Handovers.UpdateOpened(ctx, ledger.TableRootAssignments, a.ID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
			o.Record, err = json.Marshal(a)
			return &o, nil, err
		}); err != nil {
			t.Fatal(err)
		}
	}
	worker.reply <- app.PromptResult{FinalText: "Opened the Root."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, worker.q.Bot.Key, request.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	// The ordinary peer exchange still gets its own reply to the original
	// request. It is independent of Root reports and reminders.
	peerReply := fixtureReceive(t, f.p.sessions)
	peerPrompt := fixtureReceive(t, f.p.sent)
	if peerReply.q.Bot.Key != requester.Key || peerPrompt.Turn.Origin != pa.BotReplyOrigin {
		t.Fatalf("unexpected peer reply: %+v", peerPrompt.Turn)
	}
	peerReply.reply <- app.PromptResult{FinalText: "Acknowledged the dispatch."}
	now := time.Now().UTC().Add(time.Second)
	b.Ledger.Clock = func() time.Time { return now }
	row := session.Session{ID: a.Executor.TerminalID, Assistant: session.Assistant(a.Assistant),
		Backend: session.Backend(a.Executor.Backend), ConversationID: "fixture-root-conversation", State: session.StateIdle,
		Evidence: session.EvidenceRegistry, Observation: session.Observation{Freshness: session.FreshnessCurrent, ObservedAt: now}}
	b.Host.Live = func(context.Context) []session.Session { return []session.Session{row} }
	d := botsvc.RootReminder{AssignmentID: a.ID, Conversation: row.ConversationID, Conditions: model.RootUnreportedLanded,
		State: row.State, Commit: strings.Repeat("a", 40), Tail: "Tests ended.", Language: "zh-Hant", At: now}
	over := cloneAssistantBridge(b.Bots.CurrentAssistantBridge())
	deliverReminder := over.OnRootReminded
	var attempts int
	over.OnRootReminded = func(ctx context.Context, reminder botsvc.RootReminder, owner model.RootBotOwner) error {
		attempts++
		if err := deliverReminder(ctx, reminder, owner); err != nil {
			return err
		}
		if attempts == 1 {
			return errors.New("injected failure after writing the reminder and admitting its Bot turn")
		}
		return nil
	}
	b.Bots.SetAssistantBridge(over)
	for range 2 {
		if err := botsvc.RecordRootReminder(ctx, b.Ledger.Store.Handovers, b.Ledger.Now, d); err != nil {
			t.Fatal(err)
		}
		now = now.Add(4 * time.Minute)
		b.RecoverEffects(ctx)
	}
	review := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	if review.q.Bot.Key != worker.q.Bot.Key || !strings.Contains(prompt.Text, "message_work") {
		t.Fatalf("wrong Root reminder review: %+v", prompt.Turn)
	}
	export, err := f.h.store.Export(ctx, worker.q.Bot.Key)
	if err != nil || len(export.WorkLinks) != 1 || export.WorkLinks[0].State != pa.WorkExecuting {
		t.Fatalf("reminder settled the work or dropped its link: %+v %v", export.WorkLinks, err)
	}
	var reminders, turns int
	for _, m := range export.Messages {
		if strings.HasPrefix(m.ID, "work-root-reminder-"+a.ID) {
			reminders++
			for _, text := range []string{"尚未回報", "關閉決策未明", d.Commit, d.Tail} {
				if !strings.Contains(m.Text, text) {
					t.Errorf("reminder omitted %q: %s", text, m.Text)
				}
			}
			if w := m.Work; w == nil || w.Kind != pa.WorkEventReminder || w.Reminder != "landed" || w.Commit != d.Commit {
				t.Errorf("root reminder work event = %+v", m.Work)
			}
		}
	}
	for _, turn := range export.Turns {
		if pa.WorkCompletionTask(turn) == a.ID {
			turns++
		}
	}
	if attempts != 2 || reminders != 1 || turns != 1 {
		t.Fatalf("same condition used %d attempts and wrote %d reminders and %d turns", attempts, reminders, turns)
	}
	review.reply <- app.PromptResult{FinalText: "Waiting for the actual report."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, worker.q.Bot.Key, prompt.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})

	// A queued reminder becomes obsolete if the report arrives before the
	// next outbox pass. The report still has its own completion turn.
	d.Conditions = model.RootUnreportedIdle
	if err = botsvc.RecordRootReminder(ctx, b.Ledger.Store.Handovers, b.Ledger.Now, d); err != nil {
		t.Fatal(err)
	}
	close := session.ReportClose{Decision: "ready"}
	if _, err = b.ReportSessionDeliveryWithClose(ctx, row.ID, "The fix is on main.", "", contract.BrokerSessionDeliveryLanding{}, close); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	b.RecoverEffects(ctx)
	completion := fixtureReceive(t, f.p.sessions)
	completionPrompt := fixtureReceive(t, f.p.sent)
	if completion.q.Bot.Key != worker.q.Bot.Key || strings.Contains(completionPrompt.Text, "quoted reminder") {
		t.Fatalf("wrong Root completion: %+v", completionPrompt.Turn)
	}
	completion.reply <- app.PromptResult{FinalText: "Reviewed the result."}
	updated, err := f.h.store.Export(ctx, worker.q.Bot.Key)
	if err != nil || len(updated.WorkLinks) != 1 || updated.WorkLinks[0].State != pa.WorkCompleted || updated.WorkLinks[0].Close != close {
		t.Fatalf("report did not update the opener's link: %+v, %v", updated.WorkLinks, err)
	}
	for _, other := range []pa.Bot{opener, requester} {
		export, err := f.h.store.Export(ctx, other.Key)
		if err != nil {
			t.Fatal(err)
		}
		for _, work := range export.WorkLinks {
			if work.TaskID == a.ID {
				t.Fatalf("Root link projected into %s: %+v", other.Key.BotID, work)
			}
		}
		for _, msg := range export.Messages {
			if strings.Contains(msg.ID, a.ID) || strings.Contains(msg.Text, "The fix is on main.") {
				t.Fatalf("Root notice projected into %s: %s", other.Key.BotID, msg.ID)
			}
		}
	}
}
