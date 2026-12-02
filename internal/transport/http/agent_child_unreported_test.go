package http

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func seedBotChildTask(t *testing.T, s *Server, r orchestrator.Record) {
	t.Helper()
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	row := store.BrokerRow{
		ID: r.ID, Project: r.ProjectDir, Repository: r.Repository,
		Assistant: r.Assistant, State: string(r.State),
		CreatedAt: r.CreatedAt, UpdatedAt: r.CreatedAt,
		SecretHash: "hash", Record: raw,
	}
	if _, err := s.store.CreateBrokerTask(t.Context(), row, nil); err != nil {
		t.Fatal(err)
	}
}

func TestChildReminderSweepDetectsIdleStuckAndDeliveryUnknownAcrossRestarts(t *testing.T) {
	s, p, repo, _, _ := autoCloseFixture(t)
	ctx := t.Context()
	start := time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC)
	s.broker.Clock = func() time.Time { return start }

	var notices []orchestrator.WorkerReminder
	s.broker.AssistantWorkReminded = func(_ context.Context, d orchestrator.WorkerReminder, _ orchestrator.AssistantOwner) error {
		notices = append(notices, d)
		return nil
	}
	s.sessionTailRead = func(session.Session) (transcript.Page, error) {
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
		AssistantOwner:      owner,
		AssistantReview:     &orchestrator.AssistantReview{Round: 1},
	}
	seedBotChildTask(t, s, task)

	// Before the 2-minute idle threshold, no reminder fires.
	s.childReminderPass(ctx, []session.Session{p.s}, start.Add(workAutoCloseIdleLimit-time.Second))
	s.broker.RecoverEffects(ctx)
	if len(notices) != 0 {
		t.Fatalf("unexpected reminder before idle limit: %+v", notices)
	}

	// Simulate a daemon restart by clearing in-memory workAutoClose maps: durable
	// roundStart + persisted Activity.At still triggers immediately at 2m.
	s.workClose.childIdleSince = nil
	s.childReminderPass(ctx, []session.Session{p.s}, start.Add(workAutoCloseIdleLimit))
	s.childReminderPass(ctx, []session.Session{p.s}, start.Add(workAutoCloseIdleLimit+time.Minute))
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
	seedBotChildTask(t, s, task2)

	// Clear in-memory state again to verify restart durability.
	s.workClose.childIdleSince = nil
	afterUnknown := start.Add(10*time.Minute + workAutoCloseIdleLimit)
	s.broker.Clock = func() time.Time { return afterUnknown }
	s.childReminderPass(ctx, []session.Session{p.s}, afterUnknown)
	s.childReminderPass(ctx, []session.Session{p.s}, afterUnknown.Add(time.Minute))
	s.broker.RecoverEffects(ctx)
	if len(notices) != 2 || notices[1].TaskID != task2.ID || notices[1].Round != 2 ||
		notices[1].Conditions != orchestrator.WorkerUnreportedDeliveryUnknown || !notices[1].DeliveryUnknown {
		t.Fatalf("round 2 delivery_unknown reminders: %+v", notices)
	}

	// Working child with stale activity >= 15m triggers stuck once.
	p.s.State = session.StateWorking
	stuckAt := start.Add(rootUnreportedStuckLimit)
	s.broker.Clock = func() time.Time { return stuckAt }
	s.childReminderPass(ctx, []session.Session{p.s}, stuckAt)
	s.childReminderPass(ctx, []session.Session{p.s}, stuckAt.Add(time.Minute))
	s.broker.RecoverEffects(ctx)
	if len(notices) != 3 || notices[2].TaskID != task.ID || notices[2].Conditions != orchestrator.WorkerUnreportedStuck {
		t.Fatalf("stuck reminder: %+v", notices)
	}
}
