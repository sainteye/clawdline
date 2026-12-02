package projectassistantacp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestGrokBotNewAndResumeUseOwnedToolsAndWaitForReply(t *testing.T) {
	for _, method := range []string{"session/new", "session/resume"} {
		t.Run(method, func(t *testing.T) {
			p, q, path := configuredProvider(t, pa.Grok, "grok-scripted")
			q.PersistNativeSession = true
			q.Resume = method == "session/resume"
			if q.Resume {
				q.Binding.NativeSessionID = "00000000-0000-4000-8000-000000000042"
			}
			ctx := t.Context()
			session, err := p.Open(ctx, q, func(context.Context, app.ProtocolEvent) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := session.Close(context.Background()); err != nil {
					t.Error(err)
				}
			})
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var request struct {
				Method string
				Params struct {
					SessionID  string
					MCPServers []struct{ Type, Name string }
					Meta       struct{ Rules string } `json:"_meta"`
				}
			}
			if json.Unmarshal(data, &request) != nil || request.Method != method || request.Params.SessionID != q.Binding.NativeSessionID ||
				len(request.Params.MCPServers) != 1 || request.Params.MCPServers[0].Name != "clawdline" || request.Params.MCPServers[0].Type != "http" ||
				!strings.Contains(request.Params.Meta.Rules, q.Bot.Instructions.Text) {
				t.Fatalf("wrong native session request: method=%s session=%s", request.Method, request.Params.SessionID)
			}
			promptCtx, stop := context.WithTimeout(ctx, time.Second)
			defer stop()
			pending, err := session.Send(promptCtx, app.PromptRequest{Turn: pa.Turn{ID: "grok-turn", Fence: q.Binding.Fence}, Text: "Scripted test input"})
			if err != nil {
				t.Fatal(err)
			}
			reply, err := pending.Wait(promptCtx)
			if err != nil || reply.FinalText != "Scripted Grok reply" {
				t.Fatalf("reply=%q err=%v", reply.FinalText, err)
			}
		})
	}
}

func TestGrokBotReportsContextAcrossAnACPReply(t *testing.T) {
	for _, mode := range []string{"grok-scripted", "grok-no-context"} {
		t.Run(mode, func(t *testing.T) {
			p, q, _ := configuredProvider(t, pa.Grok, mode)
			events := make(chan struct{}, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			session, err := p.Open(ctx, q, func(context.Context, app.ProtocolEvent) error {
				select {
				case events <- struct{}{}:
				default:
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := session.Close(context.Background()); err != nil {
					t.Error(err)
				}
			})
			reader := nativeContextReader(t, session)
			assertUsage := func(used, window int64) {
				t.Helper()
				got := reader.NativeContext()
				if mode == "grok-no-context" {
					used, window = 0, 0
				}
				if got.UsageKnown != (window > 0) || got.UsedTokens != used || got.WindowTokens != window {
					t.Errorf("context = %+v, want %d/%d", got, used, window)
				}
			}
			assertUsage(20_000, 256_000)
			pending, err := session.Send(ctx, app.PromptRequest{Turn: pa.Turn{ID: "grok-turn", Fence: q.Binding.Fence}, Text: "Scripted test input"})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-events:
			case <-ctx.Done():
				t.Fatal("Grok reply did not stream", ctx.Err())
			}
			assertUsage(21_000, 256_000)
			if reply, err := pending.Wait(ctx); err != nil || reply.FinalText != "Scripted Grok reply" {
				t.Fatalf("reply=%q err=%v", reply.FinalText, err)
			}
			assertUsage(23_000, 500_000)
		})
	}
}

func TestGrokBotRequiresCachedPersonalLoginBeforeNativeSession(t *testing.T) {
	for mode, field := range map[string]string{"grok-signed-out": "grok_login", "grok-backed-key": "grok_auth_mode_unsupported"} {
		t.Run(mode, func(t *testing.T) {
			p, q, path := configuredProvider(t, pa.Grok, mode)
			native, err := p.Open(t.Context(), q, func(context.Context, app.ProtocolEvent) error { return nil })
			var failed *pa.Failure
			if !errors.As(err, &failed) || failed.Code != pa.AuthRejected || failed.Field != field {
				t.Fatalf("wrong sign-in refusal: %v", err)
			}
			var notStarted *app.OpenNotStarted
			if native != nil || !errors.As(err, &notStarted) {
				t.Fatal("sign-in refusal did not confirm cleanup and that no session started")
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("sign-in refusal reached native session creation", err)
			}
		})
	}
}
