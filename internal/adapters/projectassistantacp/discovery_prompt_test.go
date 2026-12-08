package projectassistantacp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type discoveryPromptToolState struct {
	app.NativeTools
	off, available bool
}

func (t discoveryPromptToolState) DiscoveryAvailable(worker bool) bool { return t.available && !worker }
func (discoveryPromptToolState) Discovery(context.Context, app.DiscoveryRequest) (any, error) {
	return nil, errors.New("must not run")
}
func (t discoveryPromptToolState) DiscoveryNotEnabled() bool { return t.off }

func TestDiscoveryPromptReflectsCurrentToolAvailability(t *testing.T) {
	for _, test := range []struct {
		name  string
		tools discoveryPromptToolState
		want  string
	}{
		{"disabled", discoveryPromptToolState{off: true}, "Settings → Tools → Discovery"},
		{"enabled", discoveryPromptToolState{available: true}, "use discover_project"},
		{"unavailable", discoveryPromptToolState{}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "prompts.jsonl")
			t.Setenv("CLAWDLINE_ACP_PROMPT_LOG", path)
			client, _ := openTestClient(t, "native-context", func(context.Context, app.ProtocolEvent) error { return nil })
			err := client.initialize(t.Context(), app.OpenRequest{
				Directory: t.TempDir(), Resume: true, Binding: pa.ExecutionBinding{NativeSessionID: "scripted-session"}, Tools: test.tools,
			})
			if err != nil {
				t.Fatal(err)
			}
			const text = "請使用 Clawdline 的發現功能"
			pending, err := client.Send(t.Context(), app.PromptRequest{
				Turn: pa.Turn{ID: "discovery-request", Fence: testFence(), Origin: pa.UserOrigin},
				Text: text,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = pending.Wait(t.Context()); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var request struct {
				Params struct {
					Prompt []struct{ Text string }
				}
			}
			if err = json.Unmarshal(raw, &request); err != nil || len(request.Params.Prompt) != 1 {
				t.Fatalf("unexpected prompt: %q (%v)", raw, err)
			}
			prompt := request.Params.Prompt[0].Text
			if !strings.HasPrefix(prompt, text) || strings.Contains(prompt, "Clawdline Discovery for this turn") != (test.want != "") || !strings.Contains(prompt, test.want) {
				t.Fatalf("expected the original request and guidance %q, got %q", test.want, prompt)
			}
		})
	}
}
