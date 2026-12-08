package daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func intSessSeedBotChildTask(t *testing.T, s *Server, r orchestrator.Record) {
	t.Helper()
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	row := ledger.BrokerRow{
		ID: r.ID, Project: r.ProjectDir, Repository: r.Repository,
		Assistant: r.Assistant, State: string(r.State),
		CreatedAt: r.CreatedAt, UpdatedAt: r.CreatedAt,
		SecretHash: "hash", Record: raw,
	}
	if _, err := s.store.Tasks.Broker.CreateBrokerTask(t.Context(), row, nil); err != nil {
		t.Fatal(err)
	}
}

func TestIntSessChildReminderSweepDetectsIdleStuckAndDeliveryUnknownAcrossRestarts(t *testing.T) {
	s, p, repo, _, _ := intSessAutoCloseFixture(t)
	ctx := t.Context()
	start := time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC)
	s.broker.Clock = func() time.Time { return start }

	var notices []orchestrator.WorkerReminder
	s.broker.Bots.AssistantBridge = &orchestrator.AssistantBridgeFuncs{
		OnWorkReminded: func(_ context.Context, d orchestrator.WorkerReminder, _ orchestrator.AssistantOwner) error {
			notices = append(notices, d)
			return nil
		},
	}
	s.ext.sessionFeatures.SessionTail = func(session.Session) (transcript.Page, error) {
		return transcript.Page{Entries: []transcript.Entry{{Kind: transcript.KindAssistant, Text: "Finished round 1."}}}, nil
	}

	p.s.Backend = session.BackendOwned
	p.s.Assistant = session.AssistantAntigravity
	p.s.ID = "owned:acp:child-1"
	p.s.ConversationID = "conv-child-1"
	p.s.Observation = session.Observation{Freshness: session.FreshnessCurrent, ObservedAt: start}
	p.s.Activity = session.Activity{At: start, Evidence: session.EvidenceStructured}
	p.s.State = session.StateIdle

	owner := &orchestrator.AssistantOwner{
		Fence:   pa.Fence{Key: pa.BotKey{MachineID: "m1", BotID: "bot-1"}, ConversationID: "c1"},
		BotName: "Helper",
		TurnID:  "turn-1",
	}
	task := orchestrator.Record{
		ID:                  "11111111-1111-4111-8111-111111111111",
		Title:               "Isolate blog fetch errors",
		Assistant:           string(session.AssistantAntigravity),
		ProjectDir:          repo,
		Repository:          repo,
		State:               orchestrator.StateBriefed,
		CreatedAt:           start,
		SpawnedAt:           start,
		AcceptedAt:          start,
		ChildTerminalID:     p.s.ID,
		ChildBackend:        string(session.BackendOwned),
		ChildConversationID: p.s.ConversationID,
		RecordOwnership: brokerstate.RecordOwnership{
			AssistantOwner:  owner,
			AssistantReview: &orchestrator.AssistantReview{Round: 1},
		},
	}
	intSessSeedBotChildTask(t, s, task)

	// Before the 2-minute idle threshold, no reminder fires.
	s.intSessSweeps().SweepChildReminders(ctx, []session.Session{p.s}, start.Add(intSessWorkAutoCloseIdleLimit-time.Second))
	s.broker.RecoverEffects(ctx)
	if len(notices) != 0 {
		t.Fatalf("unexpected reminder before idle limit: %+v", notices)
	}

	// Simulate a daemon restart by clearing in-memory workAutoClose maps: durable
	// roundStart + persisted Activity.At still triggers immediately at 2m.
	intSessResetSweeps(s)
	s.intSessSweeps().SweepChildReminders(ctx, []session.Session{p.s}, start.Add(intSessWorkAutoCloseIdleLimit))
	s.intSessSweeps().SweepChildReminders(ctx, []session.Session{p.s}, start.Add(intSessWorkAutoCloseIdleLimit+time.Minute))
	s.broker.RecoverEffects(ctx)
	if len(notices) != 1 || notices[0].Conditions != orchestrator.WorkerUnreportedIdle || notices[0].Round != 1 || notices[0].Tail != "Finished round 1." {
		t.Fatalf("round 1 idle reminders: %+v", notices)
	}

	// Now test delivery_unknown on round 2 with an older round-1 activity timestamp.
	task2 := task
	task2.ID = "22222222-2222-4222-8222-222222222222"
	task2.Result = &taskdir.Result{ReportRound: 1, Status: "success"}
	task2.AssistantReview = &orchestrator.AssistantReview{
		Round:           1,
		ReportedAt:      start,
		RoundStartedAt:  start.Add(10 * time.Minute),
		Pending:         "round-2-key",
		DeliveryUnknown: true,
	}
	intSessSeedBotChildTask(t, s, task2)

	// Clear in-memory state again to verify restart durability.
	intSessResetSweeps(s)
	afterUnknown := start.Add(10*time.Minute + intSessWorkAutoCloseIdleLimit)
	s.broker.Clock = func() time.Time { return afterUnknown }
	s.intSessSweeps().SweepChildReminders(ctx, []session.Session{p.s}, afterUnknown)
	s.intSessSweeps().SweepChildReminders(ctx, []session.Session{p.s}, afterUnknown.Add(time.Minute))
	s.broker.RecoverEffects(ctx)
	if len(notices) != 2 || notices[1].TaskID != task2.ID || notices[1].Round != 2 ||
		notices[1].Conditions != orchestrator.WorkerUnreportedDeliveryUnknown || !notices[1].DeliveryUnknown {
		t.Fatalf("round 2 delivery_unknown reminders: %+v", notices)
	}

	// Working child with stale activity >= 15m triggers stuck once (including
	// when delivery_unknown is true and the worker actually started running).
	p.s.State = session.StateWorking
	stuckAt := start.Add(10*time.Minute + intSessRootUnreportedStuckLimit)
	s.broker.Clock = func() time.Time { return stuckAt }
	s.intSessSweeps().SweepChildReminders(ctx, []session.Session{p.s}, stuckAt)
	s.intSessSweeps().SweepChildReminders(ctx, []session.Session{p.s}, stuckAt.Add(time.Minute))
	s.broker.RecoverEffects(ctx)
	if len(notices) != 4 {
		t.Fatalf("expected stuck reminders for both normal and delivery_unknown children, got %+v", notices)
	}
	gotStuck := map[string]bool{}
	for _, n := range notices[2:] {
		if n.Conditions != orchestrator.WorkerUnreportedStuck {
			t.Fatalf("expected stuck condition, got %+v", n)
		}
		gotStuck[n.TaskID] = true
	}
	if !gotStuck[task.ID] || !gotStuck[task2.ID] {
		t.Fatalf("missing stuck reminder: %+v", gotStuck)
	}

	// Unknown transcript activity falls back to in-memory childIdleSince and
	// requires continuous idle readings across the threshold.
	task3 := task
	task3.ID = "33333333-3333-4333-8333-333333333333"
	task3.ChildTerminalID = "owned:acp:child-3"
	task3.ChildConversationID = "conv-child-3"
	intSessSeedBotChildTask(t, s, task3)
	row3 := p.s
	row3.ID = task3.ChildTerminalID
	row3.ConversationID = task3.ChildConversationID
	row3.State = session.StateIdle
	row3.Activity = session.Activity{}
	t0 := start.Add(30 * time.Minute)
	s.broker.Clock = func() time.Time { return t0 }
	s.intSessSweeps().SweepChildReminders(ctx, []session.Session{row3}, t0)
	s.intSessSweeps().SweepChildReminders(ctx, []session.Session{row3}, t0.Add(intSessWorkAutoCloseIdleLimit-time.Second))
	s.broker.RecoverEffects(ctx)
	if len(notices) != 4 {
		t.Fatalf("unknown-activity idle fired early: %+v", notices[4:])
	}
	s.intSessSweeps().SweepChildReminders(ctx, []session.Session{row3}, t0.Add(intSessWorkAutoCloseIdleLimit))
	s.broker.RecoverEffects(ctx)
	if len(notices) != 5 || notices[4].TaskID != task3.ID || notices[4].Conditions != orchestrator.WorkerUnreportedIdle {
		t.Fatalf("unknown-activity idle reminder: %+v", notices[4:])
	}
}

func TestIntSessChildReminderEarlyIdleDetectsNeverStartedWorker(t *testing.T) {
	s, p, repo, _, _ := intSessAutoCloseFixture(t)
	ctx := t.Context()
	start := time.Date(2026, 12, 4, 11, 0, 0, 0, time.UTC)
	s.broker.Clock = func() time.Time { return start }

	var notices []orchestrator.WorkerReminder
	s.broker.Bots.AssistantBridge = &orchestrator.AssistantBridgeFuncs{
		OnWorkReminded: func(_ context.Context, d orchestrator.WorkerReminder, _ orchestrator.AssistantOwner) error {
			notices = append(notices, d)
			return nil
		},
	}
	s.ext.sessionFeatures.SessionTail = func(session.Session) (transcript.Page, error) {
		return transcript.Page{Entries: []transcript.Entry{{Kind: transcript.KindAssistant, Text: "Still waiting."}}}, nil
	}

	owner := &orchestrator.AssistantOwner{
		Fence:   pa.Fence{Key: pa.BotKey{MachineID: "m1", BotID: "bot-1"}, ConversationID: "c1"},
		BotName: "Helper",
		TurnID:  "turn-early",
	}
	makeTask := func(id, term, conv string) orchestrator.Record {
		return orchestrator.Record{
			ID:                  id,
			Title:               "Inspect stuck worker " + id[:4],
			Assistant:           string(session.AssistantCodex),
			ProjectDir:          repo,
			Repository:          repo,
			State:               orchestrator.StateBriefed,
			CreatedAt:           start,
			SpawnedAt:           start,
			AcceptedAt:          start,
			ChildTerminalID:     term,
			ChildBackend:        string(session.BackendOwned),
			ChildConversationID: conv,
			RecordOwnership: brokerstate.RecordOwnership{
				AssistantOwner:  owner,
				AssistantReview: &orchestrator.AssistantReview{Round: 1},
			},
		}
	}

	// 1) Never-started worker: only a brief startup timestamp within idle grace, no progress notes.
	stuckTask := makeTask("44444444-4444-4444-8444-444444444444", "owned:acp:early-1", "conv-early-1")
	intSessSeedBotChildTask(t, s, stuckTask)
	stuckRow := p.s
	stuckRow.ID = stuckTask.ChildTerminalID
	stuckRow.Backend = session.BackendOwned
	stuckRow.Assistant = session.AssistantCodex
	stuckRow.ConversationID = stuckTask.ChildConversationID
	stuckRow.State = session.StateWorking
	stuckRow.Observation = session.Observation{Freshness: session.FreshnessCurrent, ObservedAt: start}
	stuckRow.Activity = session.Activity{At: start.Add(30 * time.Second), Evidence: session.EvidenceStructured}

	// 2) Worker with a progress note should NOT trigger early_idle.
	notedTask := makeTask("55555555-5555-4555-8555-555555555555", "owned:acp:early-2", "conv-early-2")
	intSessSeedBotChildTask(t, s, notedTask)
	if _, _, err := s.store.Tasks.Broker.AppendBrokerNote(ctx, notedTask.ID, "Running tests"); err != nil {
		t.Fatal(err)
	}
	notedRow := stuckRow
	notedRow.ID = notedTask.ChildTerminalID
	notedRow.ConversationID = notedTask.ChildConversationID

	// 3) Worker with sustained transcript activity well after startup should NOT trigger early_idle.
	activeTask := makeTask("66666666-6666-4666-8666-666666666666", "owned:acp:early-3", "conv-early-3")
	intSessSeedBotChildTask(t, s, activeTask)
	activeRow := stuckRow
	activeRow.ID = activeTask.ChildTerminalID
	activeRow.ConversationID = activeTask.ChildConversationID
	activeRow.Activity = session.Activity{At: start.Add(intSessWorkAutoCloseIdleLimit + time.Minute), Evidence: session.EvidenceStructured}

	rows := []session.Session{stuckRow, notedRow, activeRow}
	// Before the 5-minute early-idle threshold, nothing fires.
	before := start.Add(intSessWorkerEarlyIdleLimit - time.Second)
	s.broker.Clock = func() time.Time { return before }
	s.intSessSweeps().SweepChildReminders(ctx, rows, before)
	if len(notices) != 0 {
		t.Fatalf("unexpected early_idle reminder before 5m: %+v", notices)
	}

	// At 5m30s (5m after startup burst, well under 15m), only stuckTask fires once.
	at := start.Add(30*time.Second + intSessWorkerEarlyIdleLimit)
	s.broker.Clock = func() time.Time { return at }
	s.intSessSweeps().SweepChildReminders(ctx, rows, at)
	s.intSessSweeps().SweepChildReminders(ctx, rows, at.Add(time.Minute))
	if len(notices) != 1 || notices[0].TaskID != stuckTask.ID || notices[0].Conditions != orchestrator.WorkerUnreportedEarlyIdle {
		t.Fatalf("early_idle notices = %+v, want single early_idle for %s", notices, stuckTask.ID)
	}
}
