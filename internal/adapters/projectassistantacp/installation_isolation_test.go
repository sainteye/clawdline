package projectassistantacp

import (
	"context"
	"strings"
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

func TestIsolatedClaudeEnvironmentPreservesVersionedModelCatalog(t *testing.T) {
	inst := ClaudeInstallation{
		Adapter: "/opt/claude-agent-acp/dist/index.js",
		tools:   nativeTools{Node: "/opt/node", CLI: "/opt/claude"},
	}
	cfg, cleanup, err := inst.isolatedWithHistory(context.Background(), t.TempDir(), pa.Bot{Key: pa.BotKey{MachineID: "m1", BotID: "b1"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	env := map[string]string{}
	for _, kv := range cfg.Environment {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	for k, want := range map[string]string{
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1",
		"DISABLE_ERROR_REPORTING":         "1",
		"DISABLE_AUTOUPDATER":             "1",
	} {
		if env[k] != want {
			t.Fatalf("env[%q] = %q, want %q", k, env[k], want)
		}
	}
	for _, forbidden := range []string{"DISABLE_TELEMETRY", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"} {
		if _, present := env[forbidden]; present {
			t.Fatalf("env[%q] must not be forced on because it hides Claude Code's versioned models", forbidden)
		}
	}
}
