package projectassistantacp

import (
	"context"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type stubProviderSession struct{}

func (stubProviderSession) SessionID() string { return "sess-1" }
func (stubProviderSession) Send(context.Context, app.PromptRequest) (app.PendingPrompt, error) {
	return nil, nil
}
func (stubProviderSession) Answer(context.Context, string, string) error { return nil }
func (stubProviderSession) Cancel(context.Context) error                 { return nil }
func (stubProviderSession) Close(context.Context) error                  { return nil }

type stubHookSteeringSession struct {
	stubProviderSession
	hookSteering bool
	puller       func(context.Context) ([]app.PromptRequest, error)
}

func (s *stubHookSteeringSession) SupportsSteering(bool) bool { return s.hookSteering }
func (s *stubHookSteeringSession) Steer(context.Context, app.PromptRequest) (app.SteerOutcome, error) {
	return app.SteerJoined, nil
}
func (s *stubHookSteeringSession) UsesHookSteering() bool { return s.hookSteering }
func (s *stubHookSteeringSession) SetSteerPuller(fn func(context.Context) ([]app.PromptRequest, error)) {
	s.puller = fn
}

func TestIsolatedNativeSessionForwardsHookSteering(t *testing.T) {
	underlying := &stubHookSteeringSession{hookSteering: true}
	var session app.ProviderSession = &isolatedNativeSession{
		ProviderSession: underlying,
		cleanup:         func() {},
	}
	hookSession, ok := session.(app.HookSteeringSession)
	if !ok {
		t.Fatal("isolatedNativeSession must satisfy app.HookSteeringSession")
	}
	if !hookSession.UsesHookSteering() {
		t.Fatal("UsesHookSteering should forward true from underlying HookSteeringSession")
	}
	called := false
	hookSession.SetSteerPuller(func(context.Context) ([]app.PromptRequest, error) {
		called = true
		return []app.PromptRequest{{Turn: pa.Turn{ID: "turn-1"}, Text: "steer"}}, nil
	})
	if underlying.puller == nil {
		t.Fatal("SetSteerPuller was not forwarded to underlying session")
	}
	items, err := underlying.puller(context.Background())
	if err != nil || !called || len(items) != 1 || items[0].Text != "steer" {
		t.Fatalf("unexpected forwarded puller result: called=%t items=%+v err=%v", called, items, err)
	}

	underlying.hookSteering = false
	if hookSession.UsesHookSteering() {
		t.Fatal("UsesHookSteering should reflect underlying false")
	}

	plain := &isolatedNativeSession{
		ProviderSession: stubProviderSession{},
		cleanup:         func() {},
	}
	if plain.UsesHookSteering() {
		t.Fatal("plain ProviderSession without HookSteeringSession must report UsesHookSteering=false")
	}
	plain.SetSteerPuller(func(context.Context) ([]app.PromptRequest, error) { return nil, nil })
}
