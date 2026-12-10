package projectassistanthost

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestHostWorkerReminderWakesBotAndWorkStatusObservesLiveSession(t *testing.T) {
	now := time.Date(2026, 12, 2, 11, 5, 0, 0, time.UTC)
	n := startNative(t, func(f *hostFixture) {
		b := f.rawBroker
		b.Ledger.Clock = func() time.Time { return now }
		b.Beat.Reading = func(context.Context) session.Inventory {
			return session.Inventory{
				Complete:   true,
				Provenance: "tmux",
				Sessions: []session.Session{{
					ID:             "%80",
					Backend:        session.BackendTmux,
					Assistant:      session.AssistantCodex,
					ConversationID: "worker-conversation",
					State:          session.StateIdle,
					Observation:    session.Observation{Freshness: session.FreshnessCurrent, ObservedAt: now},
					Activity:       session.Activity{At: now.Add(-3 * time.Minute), Evidence: session.EvidenceStructured},
				}},
			}
		}
		b.Host.Sessions = brokerstate.SessionObserverPortFuncs{OnWorkSessionTail: func(session.Session) string {
			return "Finished edits but did not run task finish."
		}}
	})
	ctx, b := t.Context(), n.f.rawBroker
	link := dispatchUnrequested(t, n, "worker-reminder-dispatch")
	dir := b.Ledger.Resources.Tasks.Path(link.TaskID)
	_, secret, err := taskdir.LoadCredential(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Ledger.Accept(ctx, link.TaskID, secret); err != nil {
		t.Fatal(err)
	}
	b.Beat.Pass(ctx)

	r, _, err := b.Ledger.Record(ctx, link.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	d := botsvc.WorkerReminder{
		TaskID:       r.ID,
		Round:        1,
		Conversation: r.ChildConversationID,
		Conditions:   model.WorkerUnreportedIdle,
		State:        session.StateIdle,
		Tail:         "Finished edits but did not run task finish.",
		Language:     "zh-Hant",
		At:           now,
	}
	if err := b.RecordWorkerReminder(ctx, d); err != nil {
		t.Fatal(err)
	}
	b.RecoverEffects(ctx)

	tools := fixtureReceive(t, n.openedTools)
	review := fixtureReceive(t, n.f.p.sessions)
	prompt := fixtureReceive(t, n.f.p.sent)
	if review.q.Bot.Key != n.bot.Key || !strings.Contains(prompt.Text, "work_status") || !strings.Contains(prompt.Text, "message_work") {
		t.Fatalf("unexpected worker reminder prompt: %+v", prompt)
	}

	view, err := tools.WorkStatusWithSession(ctx, r.ID)
	if err != nil || view.Session == nil || view.Session.State != string(session.StateIdle) ||
		view.Session.IdleSeconds != 180 || view.Session.ExpectedReportRound != 1 ||
		view.Session.LastOutput != d.Tail {
		t.Fatalf("WorkStatusWithSession = %+v, err = %v", view, err)
	}

	review.reply <- app.PromptResult{FinalText: "Checked status and reminded the worker."}
	fixtureEventually(t, func() bool {
		turn, err := n.f.h.store.Turn(ctx, n.bot.Key, prompt.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})

	export, err := n.f.h.store.Export(ctx, n.bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	var foundReminder bool
	for _, m := range export.Messages {
		if strings.HasPrefix(m.ID, "work-child-reminder-"+r.ID+"-r1-") {
			foundReminder = true
			for _, want := range []string{"第 1 輪", "尚未回報", d.Tail, "work_status"} {
				if !strings.Contains(m.Text, want) {
					t.Errorf("reminder message missing %q: %s", want, m.Text)
				}
			}
			if w := m.Work; w == nil || w.Kind != pa.WorkEventReminder || w.TaskID != r.ID || w.Round != 1 || w.Reminder == "" {
				t.Errorf("reminder work event = %+v", m.Work)
			}
		}
	}
	if !foundReminder {
		t.Fatalf("worker reminder message not written to chat: %+v", export.Messages)
	}

	// The actual round 1 report still triggers its own independent review turn.
	reportBotWorkRound(t, b, r.ID, "Round 1 completed.", 1)
	_ = fixtureReceive(t, n.openedTools)
	reportReview := fixtureReceive(t, n.f.p.sessions)
	reportPrompt := fixtureReceive(t, n.f.p.sent)
	if reportReview.q.Bot.Key != n.bot.Key || strings.Contains(reportPrompt.Text, "quoted reminder") {
		t.Fatalf("expected real report review turn, got: %+v", reportPrompt)
	}
	reportReview.reply <- app.PromptResult{FinalText: "Reviewed round 1."}
	fixtureEventually(t, func() bool {
		turn, err := n.f.h.store.Turn(ctx, n.bot.Key, reportPrompt.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
}
