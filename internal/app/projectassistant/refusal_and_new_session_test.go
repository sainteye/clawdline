package projectassistant

import (
	"context"
	"strings"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestNewSessionAcknowledgesUnknownAndWakesQueue(t *testing.T) {
	f := newRuntimeFixture(t)
	first, err := f.submit(t, "first", "first prompt")
	if err != nil {
		t.Fatal(err)
	}
	_ = receivePrompt(t, f.provider)
	// Queue a second message while the first turn is running so it waits behind it.
	queued, err := f.submit(t, "second", "queued follow-up")
	if err != nil {
		t.Fatalf("queue second: %v", err)
	}
	f.provider.session().err <- runtimeFailure(pa.ExecutionEffectUnknown, "prompt_stopped")
	awaitTurn(t, f, first.ResourceID, pa.TurnUnknown)
	if got := f.turn(t, queued.ResourceID); got.State != pa.TurnQueued {
		t.Fatalf("queued turn state = %s, want queued", got.State)
	}

	f.store.mu.Lock()
	expectedVersion := f.store.bot.Version
	f.store.mu.Unlock()
	resetCmd := pa.Command{Key: f.key, Operation: pa.EditOperation, IdempotencyKey: "new-session-unlock", ContentHash: strings.Repeat("c", 64)}
	if _, err := f.r.NewSession(context.Background(), resetCmd, expectedVersion); err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	if settled := f.turn(t, first.ResourceID); settled.State != pa.TurnFailed || settled.Failure == nil || settled.Failure.Field != "acknowledged" {
		t.Fatalf("old unknown turn = %+v, want failed/acknowledged", settled)
	}

	// The queued turn must wake and run on a fresh session without waiting for another user send.
	q2 := receivePrompt(t, f.provider)
	if q2.Turn.ID != queued.ResourceID {
		t.Fatalf("woken turn = %s, want %s", q2.Turn.ID, queued.ResourceID)
	}
	f.provider.session().reply <- PromptResult{FinalText: "reviewed in fresh session"}
	awaitTurn(t, f, queued.ResourceID, pa.TurnSucceeded)
}

func TestRefusalWithoutToolFailsWithoutBlockingQueue(t *testing.T) {
	f := newRuntimeFixture(t)
	first, err := f.submit(t, "refused", "first prompt")
	if err != nil {
		t.Fatal(err)
	}
	_ = receivePrompt(t, f.provider)
	f.provider.session().err <- &PromptRefusalFailure{
		Detail:   "API Error: model safeguards flagged this message",
		NoEffect: true,
		Cause:    runtimeFailure(pa.Unsupported, "prompt_refusal"),
	}
	awaitTurn(t, f, first.ResourceID, pa.TurnFailed)
	got := f.turn(t, first.ResourceID)
	if got.Failure == nil || got.Failure.Field != "prompt_refusal" || got.Failure.Detail != "API Error: model safeguards flagged this message" {
		t.Fatalf("unexpected refusal failure: %+v", got.Failure)
	}

	// Queue is not blocked: even a host notice runs immediately after a zero-effect refusal.
	f.store.mu.Lock()
	fence := currentFence(f.store.bot, f.store.c)
	f.store.mu.Unlock()
	noticeCmd := pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: "host-notice-2", ContentHash: strings.Repeat("d", 64)}
	second, err := f.r.Submit(context.Background(), Submission{
		Command: noticeCmd, Feature: pa.FeatureState{Enabled: true}, Source: f.source, Notice: true,
		Message: pa.SendMessage{Fence: fence, Text: "follow-up report"},
	})
	if err != nil {
		t.Fatalf("submit notice: %v", err)
	}
	q2 := receivePrompt(t, f.provider)
	if q2.Turn.ID != second.ResourceID {
		t.Fatalf("next turn = %s, want %s", q2.Turn.ID, second.ResourceID)
	}
	f.provider.session().reply <- PromptResult{FinalText: "handled"}
	awaitTurn(t, f, second.ResourceID, pa.TurnSucceeded)
}

func TestRefusalAfterToolStaysUnknownWithDetail(t *testing.T) {
	f := newRuntimeFixture(t)
	first, err := f.submit(t, "refused-after-tool", "first prompt")
	if err != nil {
		t.Fatal(err)
	}
	_ = receivePrompt(t, f.provider)
	f.provider.session().err <- &PromptRefusalFailure{
		Detail:   "API Error: safeguards stopped response after tool call",
		NoEffect: false,
		Cause:    runtimeFailure(pa.Unsupported, "prompt_refusal"),
	}
	awaitTurn(t, f, first.ResourceID, pa.TurnUnknown)
	got := f.turn(t, first.ResourceID)
	if got.Failure == nil || got.Failure.Code != pa.ExecutionEffectUnknown || got.Failure.Field != "prompt_refusal" ||
		got.Failure.Detail != "API Error: safeguards stopped response after tool call" {
		t.Fatalf("unexpected after-tool refusal failure: %+v", got.Failure)
	}
}
