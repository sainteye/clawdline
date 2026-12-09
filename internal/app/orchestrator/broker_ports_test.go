package orchestrator

import (
	"context"
	"errors"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/terminal"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/squadfiles"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestTerminalPortFuncsSupportsAndFailClosedDefaults(t *testing.T) {
	var empty brokerstate.TerminalPortFuncs
	for _, op := range []brokerstate.TerminalOp{
		brokerstate.TerminalOpType,
		brokerstate.TerminalOpTypeBoundWork,
		brokerstate.TerminalOpSubmitHeld,
		brokerstate.TerminalOpTypePrepared,
		brokerstate.TerminalOpScreen,
		brokerstate.TerminalOp(99),
	} {
		if empty.Supports(op) {
			t.Fatalf("empty TerminalPortFuncs unexpectedly supports op %d", op)
		}
	}
	ctx := context.Background()
	if err := empty.Type(ctx, "t1", "hi"); !errors.Is(err, errTerminalPortUnavailable) {
		t.Fatalf("Type error = %v, want %v", err, errTerminalPortUnavailable)
	}
	if err := empty.TypeBoundWork(ctx, session.Session{ID: "t1"}, "hi", nil); !errors.Is(err, errTerminalPortUnavailable) {
		t.Fatalf("TypeBoundWork error = %v, want %v", err, errTerminalPortUnavailable)
	}
	if err := empty.SubmitHeld(ctx, "t1", "hi"); !errors.Is(err, errTerminalPortUnavailable) {
		t.Fatalf("SubmitHeld error = %v, want %v", err, errTerminalPortUnavailable)
	}
	if err := empty.TypePrepared(ctx, "t1", "hi", nil); !errors.Is(err, errTerminalPortUnavailable) {
		t.Fatalf("TypePrepared error = %v, want %v", err, errTerminalPortUnavailable)
	}
	if empty.StashRebound() {
		t.Fatal("empty StashRebound = true, want false")
	}
	if empty.Choosing(ctx, "t1") {
		t.Fatal("empty Choosing = true, want false")
	}
	if screen, ok := empty.Screen(ctx, "t1"); ok || screen != "" {
		t.Fatalf("empty Screen = (%q, %v), want (\"\", false)", screen, ok)
	}

	var typed string
	partial := brokerstate.TerminalPortFuncs{
		OnType: func(_ context.Context, _, text string) error {
			typed = text
			return nil
		},
		OnScreen: func(_ context.Context, _ string) (string, bool) {
			return "prompt>", true
		},
	}
	if !partial.Supports(brokerstate.TerminalOpType) || !partial.Supports(brokerstate.TerminalOpScreen) {
		t.Fatal("partial TerminalPortFuncs did not report configured ops")
	}
	if partial.Supports(brokerstate.TerminalOpSubmitHeld) || partial.Supports(brokerstate.TerminalOpTypePrepared) {
		t.Fatal("partial TerminalPortFuncs reported unconfigured ops")
	}
	if err := partial.Type(ctx, "t1", "hello"); err != nil || typed != "hello" {
		t.Fatalf("partial Type = (%q, %v)", typed, err)
	}
	if screen, ok := partial.Screen(ctx, "t1"); !ok || screen != "prompt>" {
		t.Fatalf("partial Screen = (%q, %v)", screen, ok)
	}
}

func TestOwnedChildPortFuncsRequiresOpenChildForAvailability(t *testing.T) {
	ctx := context.Background()
	availableOnly := brokerstate.OwnedChildPortFuncs{
		OnAvailable:         func(context.Context) bool { return true },
		OnProviderAvailable: func(context.Context, string) bool { return true },
	}
	if availableOnly.Available(ctx) || availableOnly.ProviderAvailable(ctx, projects.AssistantGrok) {
		t.Fatal("OwnedChildPortFuncs reported available without OnOpenChild")
	}
	if err := availableOnly.CloseChild(ctx, "p", "n", "/tmp"); !errors.Is(err, errOwnedChildPortUnavailable) {
		t.Fatalf("CloseChild error = %v, want %v", err, errOwnedChildPortUnavailable)
	}

	full := brokerstate.OwnedChildPortFuncs{
		OnAvailable:         func(context.Context) bool { return true },
		OnProviderAvailable: func(_ context.Context, assistant string) bool { return assistant == projects.AssistantGrok },
		OnOpenChild: func(context.Context, brokerstate.Record, string, string, squadfiles.Files, workflowlaunch.Prepared) (brokerstate.OwnedChild, error) {
			return brokerstate.OwnedChild{Row: session.Session{ID: "owned:acp:1"}}, nil
		},
		OnCloseChild: func(context.Context, string, string, string) error { return nil },
	}
	if !full.Available(ctx) || !full.ProviderAvailable(ctx, projects.AssistantGrok) || full.ProviderAvailable(ctx, projects.AssistantClaude) {
		t.Fatal("full OwnedChildPortFuncs availability mismatch")
	}
	if !full.Supports(brokerstate.OwnedChildOpOpenChild) || !full.Supports(brokerstate.OwnedChildOpCloseChild) || full.Supports(brokerstate.OwnedChildOpOpenSession) {
		t.Fatal("full OwnedChildPortFuncs Supports mismatch")
	}
}

func TestLaunchPortFuncsWorkflowPrecedenceAndNilDefaults(t *testing.T) {
	ctx := context.Background()
	var empty brokerstate.LaunchPortFuncs
	if empty.SupportsWorkflow() {
		t.Fatal("empty LaunchPortFuncs reported SupportsWorkflow == true")
	}
	if err := empty.TrustClaudeProject("/tmp"); err != nil {
		t.Fatalf("empty TrustClaudeProject = %v", err)
	}
	if got := empty.Memory("/tmp"); got != "" {
		t.Fatalf("empty Memory = %q", got)
	}
	if got, err := empty.IntegrationInstructions(ctx, "/tmp"); err != nil || got != "" {
		t.Fatalf("empty IntegrationInstructions = (%q, %v)", got, err)
	}

	var gotAudience projects.LaunchAudience
	withBoth := brokerstate.LaunchPortFuncs{
		OnPrepareWorkflow: func(context.Context, string, string, string) (workflowlaunch.Prepared, error) {
			return workflowlaunch.Prepared{Text: "legacy"}, nil
		},
		OnPrepareWorkflowForAudience: func(_ context.Context, _, _, _ string, audience projects.LaunchAudience) (workflowlaunch.Prepared, error) {
			gotAudience = audience
			return workflowlaunch.Prepared{Text: "audience"}, nil
		},
	}
	if !withBoth.SupportsWorkflow() {
		t.Fatal("withBoth.SupportsWorkflow = false")
	}
	prep, err := withBoth.PrepareWorkflow(ctx, "/repo", "", "p1", projects.AudienceGateChecker)
	if err != nil || prep.Text != "audience" || gotAudience != projects.AudienceGateChecker {
		t.Fatalf("audience precedence failed: prep=%+v audience=%q err=%v", prep, gotAudience, err)
	}

	legacyOnly := brokerstate.LaunchPortFuncs{
		OnPrepareWorkflow: func(context.Context, string, string, string) (workflowlaunch.Prepared, error) {
			return workflowlaunch.Prepared{Text: "legacy"}, nil
		},
	}
	prep, err = legacyOnly.PrepareWorkflow(ctx, "/repo", "", "p1", projects.AudienceChild)
	if err != nil || prep.Text != "legacy" {
		t.Fatalf("legacy fallback failed: prep=%+v err=%v", prep, err)
	}
}

func TestBrokerNilPortsFailClosed(t *testing.T) {
	ctx := context.Background()
	b := New(Config{})
	if b.Host.CanType() || b.Host.CanTypeBoundWork() || b.Host.CanSubmitHeld() || b.Host.CanTypePrepared() || b.Host.CanReadScreen() {
		t.Fatal("nil TerminalIO reported supported op")
	}
	if b.Host.IsChoosing(ctx, "t1") || b.Host.StashRebound() {
		t.Fatal("nil TerminalIO reported choosing/rebound")
	}
	if s, ok := b.Host.CaptureScreen(ctx, "t1"); ok || s != "" {
		t.Fatalf("nil TerminalIO captureScreen = (%q, %v)", s, ok)
	}
	if b.Host.CanOpenOwnedChild() || b.Host.CanOpenOwnedSession() || b.Host.CanOpenOwnedSessionFor() || b.Host.CanCloseOwnedChild() {
		t.Fatal("nil OwnedChildren reported supported op")
	}
	if b.Host.SupportsWorkflow() {
		t.Fatal("nil Launch reported supportsWorkflow")
	}
	if err := b.Dispatch.TrustClaudeProject("/tmp"); err != nil {
		t.Fatalf("nil Launch trustClaudeProject = %v", err)
	}
	if got := b.Coordination.MemoryFor("/tmp"); got != "" {
		t.Fatalf("nil Launch memoryFor = %q", got)
	}
}

func termIO(b *Broker) *brokerstate.TerminalPortFuncs {
	if f, ok := b.Host.TerminalIO.(*brokerstate.TerminalPortFuncs); ok && f != nil {
		return f
	}
	f := &brokerstate.TerminalPortFuncs{OnHoldsTyped: terminal.HoldsTyped}
	b.Host.TerminalIO = f
	return f
}

func ownedIO(b *Broker) *brokerstate.OwnedChildPortFuncs {
	if f, ok := b.Host.OwnedChildren.(*brokerstate.OwnedChildPortFuncs); ok && f != nil {
		return f
	}
	f := &brokerstate.OwnedChildPortFuncs{}
	b.Host.OwnedChildren = f
	return f
}

func launchIO(b *Broker) *brokerstate.LaunchPortFuncs {
	if f, ok := b.Host.Launch.(*brokerstate.LaunchPortFuncs); ok && f != nil {
		return f
	}
	f := &brokerstate.LaunchPortFuncs{}
	b.Host.Launch = f
	return f
}
