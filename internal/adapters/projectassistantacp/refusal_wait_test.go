package projectassistantacp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/acprpc"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func newRefusalWaitFixture(t *testing.T, agent pa.Agent, sessionFailures bool) *Client {
	t.Helper()
	c := &Client{
		fence:   testFence(),
		agent:   agent,
		pending: acprpc.NewPendingTable[pendingMeta](),
		sink:    func(context.Context, app.ProtocolEvent) error { return nil },
		caps:    clientCapabilities{sessionFailures: sessionFailures},
	}
	c.session.id = "sess-1"
	c.turn.id = "turn-1"
	return c
}

func waitSyntheticPrompt(t *testing.T, c *Client, payload string) (app.PromptResult, error) {
	t.Helper()
	entry, err := c.pending.Register(pendingMeta{})
	if err != nil {
		t.Fatalf("register pending: %v", err)
	}
	c.pending.ResolveFunc(entry.ID, func(pendingMeta) response {
		return response{Value: json.RawMessage(payload)}
	})
	p := &promptPending{rpc: &pendingRPC{c: c, entry: entry}}
	return p.Wait(context.Background())
}

func TestACPRefusalToolObservedAndAIRPrecedence(t *testing.T) {
	t.Run("text-only refusal sets NoEffect true and preserves detail", func(t *testing.T) {
		c := newRefusalWaitFixture(t, pa.ClaudeCode, false)
		update := `{"sessionId":"sess-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"API Error: safeguards flagged this message"}}}`
		if err := c.handleSessionUpdate(json.RawMessage(update)); err != nil {
			t.Fatalf("handleSessionUpdate: %v", err)
		}
		_, err := waitSyntheticPrompt(t, c, `{"stopReason":"refusal"}`)
		var refusalErr *app.PromptRefusalFailure
		if !errors.As(err, &refusalErr) || !refusalErr.NoEffect || refusalErr.Detail != "API Error: safeguards flagged this message" {
			t.Fatalf("got err=%v refusal=%+v", err, refusalErr)
		}
	})

	t.Run("tool_call before refusal sets NoEffect false", func(t *testing.T) {
		c := newRefusalWaitFixture(t, pa.ClaudeCode, false)
		update := `{"sessionId":"sess-1","update":{"sessionUpdate":"tool_call","toolCallId":"tc-1","title":"bash","status":"in_progress"}}`
		if err := c.handleSessionUpdate(json.RawMessage(update)); err != nil {
			t.Fatalf("handleSessionUpdate: %v", err)
		}
		_, err := waitSyntheticPrompt(t, c, `{"stopReason":"refusal","text":"refused after tool"}`)
		var refusalErr *app.PromptRefusalFailure
		if !errors.As(err, &refusalErr) || refusalErr.NoEffect {
			t.Fatalf("expected NoEffect=false after tool_call, got err=%v refusal=%+v", err, refusalErr)
		}
	})

	t.Run("tool_call_update before refusal sets NoEffect false", func(t *testing.T) {
		c := newRefusalWaitFixture(t, pa.ClaudeCode, false)
		update := `{"sessionId":"sess-1","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-2","title":"bash","status":"completed"}}`
		if err := c.handleSessionUpdate(json.RawMessage(update)); err != nil {
			t.Fatalf("handleSessionUpdate: %v", err)
		}
		_, err := waitSyntheticPrompt(t, c, `{"stopReason":"refusal","text":"refused after update"}`)
		var refusalErr *app.PromptRefusalFailure
		if !errors.As(err, &refusalErr) || refusalErr.NoEffect {
			t.Fatalf("expected NoEffect=false after tool_call_update, got err=%v refusal=%+v", err, refusalErr)
		}
	})

	t.Run("prior turn tool does not taint next turn text-only refusal", func(t *testing.T) {
		c := newRefusalWaitFixture(t, pa.ClaudeCode, false)
		c.turn.toolObserved = true
		if _, err := waitSyntheticPrompt(t, c, `{"stopReason":"end_turn","text":"done"}`); err != nil {
			t.Fatalf("first turn: %v", err)
		}
		// Reset state as Send() does for the next turn.
		c.turn.id = "turn-2"
		c.turn.partial, c.turn.segmentStart, c.turn.segmentClosed, c.turn.messageID = "", 0, false, ""
		c.turn.answerStart, c.turn.toolSinceText, c.turn.toolObserved = 0, false, false
		_, err := waitSyntheticPrompt(t, c, `{"stopReason":"refusal","text":"API Error: blocked"}`)
		var refusalErr *app.PromptRefusalFailure
		if !errors.As(err, &refusalErr) || !refusalErr.NoEffect {
			t.Fatalf("expected clean turn NoEffect=true, got err=%v refusal=%+v", err, refusalErr)
		}
	})

	t.Run("AIR sessionFailure takes precedence over stopReason refusal", func(t *testing.T) {
		c := newRefusalWaitFixture(t, pa.Codex, true)
		payload := `{"stopReason":"refusal","_meta":{"jetbrains":{"air":{"version":1,"sessionFailure":{"id":"turn:error","revision":1,"severity":"error","category":"limit","title":"Try again later.","actions":["retry"]}}}}}`
		_, err := waitSyntheticPrompt(t, c, payload)
		var refusalErr *app.PromptRefusalFailure
		if errors.As(err, &refusalErr) {
			t.Fatalf("AIR sessionFailure was bypassed by refusal branch: %+v", refusalErr)
		}
		var limitErr *app.PromptLimitFailure
		if !errors.As(err, &limitErr) {
			t.Fatalf("expected PromptLimitFailure from AIR sessionFailure, got %T %v", err, err)
		}
	})
}
