package orchestrator

import (
	"context"
	"errors"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestObserveAssistantWorkSessionReportsLiveStateIdleAndTail(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	now := time.Date(2026, 12, 2, 11, 5, 0, 0, time.UTC)
	b.Clock = func() time.Time { return now }
	r, secret, _ := startAssistantReview(t, b, ctx, q)
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)

	termIO(b).OnType = func(context.Context, string, string) error {
		return errors.New("delivery not confirmed")
	}
	if _, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "Round 2.", "uncertain-key"); refusalCode(err) != "work_message_delivery_unconfirmed" {
		t.Fatalf("expected delivery_unconfirmed, got %v", err)
	}

	activityAt := now.Add(-3 * time.Minute)
	b.Reading = func(context.Context) session.Inventory {
		return session.Inventory{
			Complete:   true,
			Provenance: "tmux",
			Sessions: []session.Session{{
				ID:             r.ChildTerminalID,
				Backend:        session.Backend(r.ChildBackend),
				Assistant:      session.Assistant(r.Assistant),
				ConversationID: r.ChildConversationID,
				State:          session.StateIdle,
				Observation:    session.Observation{Freshness: session.FreshnessCurrent, ObservedAt: now},
				Activity:       session.Activity{At: activityAt, Evidence: session.EvidenceStructured},
			}},
		}
	}
	b.testSessions().OnWorkSessionTail = func(s session.Session) string {
		return "Finished round 1 and waiting."
	}

	obs, err := b.ObserveAssistantWorkSession(ctx, q.Actor, r.ID)
	if err != nil || obs == nil {
		t.Fatalf("ObserveAssistantWorkSession: %+v %v", obs, err)
	}
	if obs.State != string(session.StateIdle) || obs.IdleSeconds != 180 || !obs.DeliveryUnknown ||
		obs.ExpectedReportRound != 2 || obs.LastOutput != "Finished round 1 and waiting." ||
		obs.Freshness != string(session.FreshnessCurrent) {
		t.Fatalf("unexpected observation: %+v", obs)
	}

	// Incomplete inventory reports unknown rather than falsely claiming offline.
	b.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Complete: false, Provenance: "tmux"}
	}
	obs, err = b.ObserveAssistantWorkSession(ctx, q.Actor, r.ID)
	if err != nil || obs.State != "unknown" {
		t.Fatalf("incomplete inventory observation: %+v %v", obs, err)
	}

	// Complete inventory without the session reports offline.
	b.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Complete: true, Provenance: "tmux", Sources: map[string]bool{r.ChildBackend: true}}
	}
	obs, err = b.ObserveAssistantWorkSession(ctx, q.Actor, r.ID)
	if err != nil || obs.State != "offline" {
		t.Fatalf("missing session observation: %+v %v", obs, err)
	}

	// Unrelated forged actor cannot inspect another Bot's work Session.
	forged := q.Actor
	forged.Fence.Key.BotID = "other-bot"
	if _, err := b.ObserveAssistantWorkSession(ctx, forged, r.ID); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("foreign actor observation: %v", err)
	}
}

func TestRecordWorkerReminderDeduplicatesPerRoundAndResetsOnNextRound(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	now := time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)
	b.Clock = func() time.Time { return now }
	var delivered []WorkerReminder
	testBridge(b).OnWorkReminded = func(_ context.Context, d WorkerReminder, _ AssistantOwner) error {
		delivered = append(delivered, d)
		return nil
	}
	r, secret, _ := startAssistantReview(t, b, ctx, q)

	d1 := WorkerReminder{
		TaskID: r.ID, Round: 1, Conversation: r.ChildConversationID,
		Conditions: WorkerUnreportedIdle, State: session.StateIdle,
		Tail: "Done but forgot task finish", Language: "zh-Hant", At: now,
	}
	for range 2 {
		if err := b.RecordWorkerReminder(ctx, d1); err != nil {
			t.Fatal(err)
		}
	}
	if len(delivered) != 1 || delivered[0].Round != 1 || delivered[0].Conditions != WorkerUnreportedIdle {
		t.Fatalf("round 1 reminders: %+v", delivered)
	}

	// Once round 1 is reported (awaiting dispatcher without delivery_unknown),
	// child reminders are ineligible.
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)
	if err := b.RecordWorkerReminder(ctx, WorkerReminder{
		TaskID: r.ID, Round: 1, Conversation: r.ChildConversationID,
		Conditions: WorkerUnreportedStuck, State: session.StateWorking, Language: "en", At: now,
	}); err != nil {
		t.Fatal(err)
	}
	if len(delivered) != 1 {
		t.Fatalf("awaiting dispatcher should not emit reminder: %+v", delivered)
	}

	// Start round 2 with unconfirmed delivery: round 2 gets a fresh reminder budget.
	termIO(b).OnType = func(context.Context, string, string) error {
		return errors.New("delivery not confirmed")
	}
	if _, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "Round 2.", "r2-unknown"); refusalCode(err) != "work_message_delivery_unconfirmed" {
		t.Fatalf("expected delivery_unconfirmed, got %v", err)
	}
	d2 := WorkerReminder{
		TaskID: r.ID, Round: 2, Conversation: r.ChildConversationID,
		Conditions: WorkerUnreportedDeliveryUnknown, State: session.StateIdle,
		DeliveryUnknown: true, Tail: "Still on round 1", Language: "zh-Hant", At: now.Add(3 * time.Minute),
	}
	for range 2 {
		if err := b.RecordWorkerReminder(ctx, d2); err != nil {
			t.Fatal(err)
		}
	}
	if len(delivered) != 2 || delivered[1].Round != 2 || delivered[1].Conditions != WorkerUnreportedDeliveryUnknown || !delivered[1].DeliveryUnknown {
		t.Fatalf("round 2 delivery_unknown reminder: %+v", delivered)
	}
}

func TestWorkerReminderSkippedWhenReportArrivesBeforeOutboxDelivery(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	now := time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)
	b.Clock = func() time.Time { return now }
	attempts := 0
	testBridge(b).OnWorkReminded = func(context.Context, WorkerReminder, AssistantOwner) error {
		attempts++
		return errors.New("temporary host unavailability")
	}
	r, secret, _ := startAssistantReview(t, b, ctx, q)
	if err := b.RecordWorkerReminder(ctx, WorkerReminder{
		TaskID: r.ID, Round: 1, Conversation: r.ChildConversationID,
		Conditions: WorkerUnreportedIdle, State: session.StateIdle,
		Language: "zh-Hant", At: now,
	}); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 {
		t.Fatalf("initial delivery attempts = %d, want 1", attempts)
	}
	// Report arrives before the deferred reminder effect retries.
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)
	now = now.Add(2 * time.Minute)
	b.RecoverEffects(ctx)
	if attempts != 1 {
		t.Fatalf("stale reminder ran after report arrived: attempts = %d", attempts)
	}
}
