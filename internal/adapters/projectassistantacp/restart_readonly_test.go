package projectassistantacp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func restartReadOnlyPeer(input io.Reader, output io.Writer, mode string) error {
	send := func(f frame) {
		f.JSONRPC = "2.0"
		b, _ := json.Marshal(f)
		fmt.Fprintln(output, string(b))
	}
	var promptID json.RawMessage
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		var f frame
		if json.Unmarshal(scanner.Bytes(), &f) != nil {
			return fmt.Errorf("invalid host frame")
		}
		switch f.Method {
		case "initialize":
			send(frame{ID: f.ID, Result: raw(map[string]any{"protocolVersion": 1})})
		case "session/new":
			send(frame{ID: f.ID, Result: raw(map[string]any{
				"sessionId": "scripted-session",
				"modes": map[string]any{
					"currentModeId":  "plan",
					"availableModes": []any{map[string]string{"id": "plan"}},
				},
			})})
		case "session/set_mode":
			send(frame{ID: f.ID, Result: raw(map[string]any{})})
		case "session/prompt":
			promptID = f.ID
			send(frame{Method: "session/update", Params: raw(map[string]any{
				"sessionId": "scripted-session",
				"update": map[string]any{
					"sessionUpdate": "tool_call", "toolCallId": "call-1",
					"title": "Read status", "kind": "read", "status": "completed",
				},
			})})
			switch mode {
			case "reject-once-permission":
				send(frame{ID: raw("perm-reject-once"), Method: "session/request_permission", Params: raw(map[string]any{
					"sessionId": "scripted-session",
					"toolCall":  map[string]any{"toolCallId": "call-2", "title": "Bash", "kind": "execute"},
					"options": []any{
						map[string]string{"optionId": "allow-once", "name": "Allow", "kind": "allow_once"},
						map[string]string{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
					},
				})})
			case "allow-only-permission":
				send(frame{ID: raw("perm-allow-only"), Method: "session/request_permission", Params: raw(map[string]any{
					"sessionId": "scripted-session",
					"toolCall":  map[string]any{"toolCallId": "call-2", "title": "Approve Plan", "kind": "switch_mode"},
					"options":   []any{map[string]string{"optionId": "allow-once", "name": "Allow", "kind": "allow_once"}},
				})})
			case "send-message":
				send(frame{ID: raw("msg-rpc"), Method: "clawdline/send_message", Params: raw(map[string]string{
					"sessionId": "scripted-session", "messageId": "m-1", "text": "Duplicate progress note",
				})})
			}
		case "":
			switch mode {
			case "reject-once-permission":
				if string(f.ID) != `"perm-reject-once"` {
					return fmt.Errorf("unexpected response ID: %s", string(f.ID))
				}
				var result struct {
					Outcome map[string]string `json:"outcome"`
				}
				if f.Error != nil || json.Unmarshal(f.Result, &result) != nil || result.Outcome["outcome"] != "selected" || result.Outcome["optionId"] != "reject-once" {
					return fmt.Errorf("expected reject-once permission outcome, got result=%s err=%+v", string(f.Result), f.Error)
				}
				send(frame{Method: "session/update", Params: raw(map[string]any{
					"sessionId": "scripted-session",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]string{"type": "text", "text": "Verified after rejected Bash."},
					},
				})})
				send(frame{ID: promptID, Result: raw(map[string]string{"stopReason": "end_turn"})})
			case "allow-only-permission":
				if string(f.ID) != `"perm-allow-only"` {
					return fmt.Errorf("unexpected response ID: %s", string(f.ID))
				}
				var result struct {
					Outcome map[string]string `json:"outcome"`
				}
				if f.Error != nil || json.Unmarshal(f.Result, &result) != nil || result.Outcome["outcome"] != "cancelled" {
					return fmt.Errorf("expected cancelled permission outcome, got result=%s err=%+v", string(f.Result), f.Error)
				}
				send(frame{Method: "session/update", Params: raw(map[string]any{
					"sessionId": "scripted-session",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]string{"type": "text", "text": "Verified after denied plan exit."},
					},
				})})
				send(frame{ID: promptID, Result: raw(map[string]string{"stopReason": "end_turn"})})
			case "send-message":
				if string(f.ID) != `"msg-rpc"` {
					return fmt.Errorf("unexpected response ID: %s", string(f.ID))
				}
				if f.Error == nil || f.Error.Message != string(pa.ReadOnly) {
					return fmt.Errorf("expected read-only RPC error, got result=%s err=%+v", string(f.Result), f.Error)
				}
				send(frame{Method: "session/update", Params: raw(map[string]any{
					"sessionId": "scripted-session",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]string{"type": "text", "text": "Verified after refused send_message."},
					},
				})})
				send(frame{ID: promptID, Result: raw(map[string]string{"stopReason": "end_turn"})})
			}
		}
	}
	return scanner.Err()
}

func TestRestartReadOnlyPermissionAndSendMessageRefusalsDoNotKillSession(t *testing.T) {
	cases := []struct {
		name string
		mode string
		want string
	}{
		{name: "reject-once permission answered in place without failing session", mode: "reject-once-permission", want: "Verified after rejected Bash."},
		{name: "allow-only permission cancelled without failing session", mode: "allow-only-permission", want: "Verified after denied plan exit."},
		{name: "send_message refused without failing session", mode: "send-message", want: "Verified after refused send_message."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input, stdin, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, output := io.Pipe()
			p := &Process{stdin: stdin, stdout: stdout, limits: testLimits(), write: make(chan struct{}, 1)}
			peerDone := make(chan error, 1)
			go func() {
				err := restartReadOnlyPeer(input, output, tc.mode)
				_ = output.CloseWithError(err)
				peerDone <- err
			}()
			var c *Client
			sink := func(ctx context.Context, e app.ProtocolEvent) error {
				if e.Permission != nil {
					for _, option := range e.Permission.Options {
						if !option.Allow && option.Kind == pa.RejectOnce {
							return c.Answer(ctx, e.Permission.NativeRequestID, option.ID)
						}
					}
					return &pa.Failure{Code: pa.ReadOnly, Field: "restart_continuation"}
				}
				if e.Message != "" {
					return &pa.Failure{Code: pa.ReadOnly, Field: "restart_continuation"}
				}
				return nil
			}
			c, err = NewClient(p, testLimits(), testFence(), sink, func([]byte) bool { return false })
			if err != nil {
				_ = stdin.Close()
				_ = input.Close()
				_ = stdout.Close()
				t.Fatal(err)
			}
			t.Cleanup(func() {
				c.fail(refusal(pa.ExecutionEffectUnknown, "fixture_closed"))
				_ = stdin.Close()
				_ = stdout.Close()
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				if !waitOwnedDone(ctx, c.life.workerDone) {
					t.Error("client consumer did not stop")
				}
				select {
				case err := <-peerDone:
					if err != nil {
						t.Errorf("peer error: %v", err)
					}
				case <-ctx.Done():
					t.Error("scripted peer did not stop")
				}
				_ = input.Close()
			})
			q := app.OpenRequest{
				Bot:             pa.Bot{Mode: "plan"},
				Directory:       t.TempDir(),
				RestartReadOnly: true,
			}
			if err := c.initialize(context.Background(), q); err != nil {
				t.Fatal(err)
			}
			pending, err := c.Send(context.Background(), app.PromptRequest{
				Turn: pa.Turn{ID: "turn-1", Fence: testFence(), RestartAttempts: 1},
				Text: "Inspect and report.",
			})
			if err != nil {
				t.Fatal(err)
			}
			result, err := pending.Wait(context.Background())
			if err != nil {
				t.Fatalf("Wait failed on read-only refusal: %v", err)
			}
			if result.FinalText != tc.want {
				t.Fatalf("FinalText = %q, want %q", result.FinalText, tc.want)
			}
		})
	}
}
