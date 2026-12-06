package projectassistantacp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type mcpMemoryErrFixture struct {
	mcpTestTools
	err         error
	needsPerson bool
}

func (m mcpMemoryErrFixture) EditMemory(context.Context, string, app.MemoryEdit) error {
	return m.err
}

func (m mcpMemoryErrFixture) MemoryNeedsPerson() bool {
	return m.needsPerson
}

func TestEditMemoryRefusalIncludesFieldAndReason(t *testing.T) {
	for _, tc := range []struct {
		field       string
		code        pa.ErrorCode
		wantSnippet string
	}{
		{"bot_reply_memory_card_append_only", pa.ScopeDenied, "correlated"},
		{"bot_reply_memory_card_append_only", pa.ScopeDenied, "append"},
		{"bot_reply_memory_card_append_only", pa.ScopeDenied, "direct"},
		{"bot_request_memory_card_append_only", pa.ScopeDenied, "append"},
		{"bot_reply_memory", pa.ScopeDenied, "another machine"},
		{"background_worker_memory_write", pa.ScopeDenied, "background"},
		{"memory_old", pa.NotFound, "read_memory"},
		{"memory_old_repeated", pa.Invalid, "more than once"},
		{"memory_revision", pa.Invalid, "at least 1"},
		{"memory_revision", pa.ContextStale, "memory changed concurrently"},
		{"memory", pa.StaleVersion, "read_memory"},
		{"memory_note", pa.NotFound, "read_memory"},
		{"memory_proposal_bytes", pa.CapacityFull, "limit"},
		{"decision_offers", pa.CapacityFull, "pending"},
		{"decision_exchange", pa.StaleVersion, "exchange state changed"},
		{"decision_exchange", pa.ScopeDenied, "cannot attach"},
		{"command", pa.IdempotencyConflict, "different"},
		{"", pa.StaleGeneration, "no longer active"},
		{"", pa.Disabled, "disabled"},
		{"", pa.OutcomeUnknown, "same idempotency_key"},
	} {
		t.Run(tc.field+"/"+string(tc.code), func(t *testing.T) {
			f := newMCPFixture(t, mcpMemoryErrFixture{err: refusal(tc.code, tc.field)})
			f.initialize(t)
			code, body := f.post(t, mcpCall("edit_memory", map[string]any{
				"idempotency_key": "refused",
				"old":             "weekly on Tuesday",
				"new":             "weekly on Wednesday",
			}), nil)
			var resp struct {
				Result struct {
					IsError bool
					Content []struct{ Text string }
				}
			}
			if code != http.StatusOK || json.Unmarshal(body, &resp) != nil || !resp.Result.IsError || len(resp.Result.Content) != 1 {
				t.Fatalf("edit_memory refusal returned %d %s", code, body)
			}
			var got struct {
				Code   string `json:"code"`
				Field  string `json:"field"`
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal([]byte(resp.Result.Content[0].Text), &got); err != nil {
				t.Fatalf("decode refusal %s: %v", resp.Result.Content[0].Text, err)
			}
			if got.Code != string(tc.code) || got.Field != tc.field || !strings.Contains(strings.ToLower(got.Reason), strings.ToLower(tc.wantSnippet)) {
				t.Fatalf("edit_memory refusal = %+v, want code=%s field=%s reason containing %q", got, tc.code, tc.field, tc.wantSnippet)
			}
		})
	}

	t.Run("malformed arguments", func(t *testing.T) {
		f := newMCPFixture(t, mcpMemoryErrFixture{})
		f.initialize(t)
		code, body := f.post(t, mcpCall("edit_memory", map[string]any{"idempotency_key": "empty-edit"}), nil)
		var resp struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if code != http.StatusOK || json.Unmarshal(body, &resp) != nil || !resp.Result.IsError || len(resp.Result.Content) != 1 {
			t.Fatalf("edit_memory malformed args returned %d %s", code, body)
		}
		var got struct {
			Code   string `json:"code"`
			Field  string `json:"field"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal([]byte(resp.Result.Content[0].Text), &got); err != nil {
			t.Fatalf("decode refusal %s: %v", resp.Result.Content[0].Text, err)
		}
		if got.Code != string(pa.Invalid) || got.Field != "mcp_memory" || !strings.Contains(got.Reason, "idempotency_key") {
			t.Fatalf("malformed arguments refusal = %+v", got)
		}
	})
}

func TestEditMemoryToolDescriptionCoversCorrelatedBotReply(t *testing.T) {
	f := newMCPFixture(t, mcpMemoryErrFixture{})
	f.initialize(t)
	code, body := f.post(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, nil)
	var resp struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"tools"`
		} `json:"result"`
	}
	if code != http.StatusOK || json.Unmarshal(body, &resp) != nil {
		t.Fatalf("tools/list returned %d %s", code, body)
	}
	var desc string
	for _, tool := range resp.Result.Tools {
		if tool.Name == "edit_memory" {
			desc = tool.Description
			break
		}
	}
	if desc == "" {
		t.Fatal("edit_memory tool not found in tools/list")
	}
	for _, want := range []string{"correlated", "awaiting_person", "append"} {
		if !strings.Contains(strings.ToLower(desc), want) {
			t.Fatalf("edit_memory description missing %q: %s", want, desc)
		}
	}
}

func TestEditMemoryResultDistinguishesSavedAndAwaitingPerson(t *testing.T) {
	for _, tc := range []struct {
		name        string
		needsPerson bool
		wantState   string
		wantMessage string
	}{
		{"direct user turn", false, "saved", ""},
		{"bot reply or request turn", true, "awaiting_person", "Not saved yet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMCPFixture(t, mcpMemoryErrFixture{needsPerson: tc.needsPerson})
			f.initialize(t)
			code, body := f.post(t, mcpCall("edit_memory", map[string]any{
				"idempotency_key": "k-state",
				"append":          "Prefer concise release summaries.",
			}), nil)
			var resp struct {
				Result struct {
					IsError bool
					Content []struct{ Text string }
				}
			}
			if code != http.StatusOK || json.Unmarshal(body, &resp) != nil || resp.Result.IsError || len(resp.Result.Content) != 1 {
				t.Fatalf("edit_memory returned %d %s", code, body)
			}
			var got struct {
				State          string `json:"state"`
				IdempotencyKey string `json:"idempotency_key"`
				Message        string `json:"message"`
			}
			if err := json.Unmarshal([]byte(resp.Result.Content[0].Text), &got); err != nil {
				t.Fatalf("decode result %s: %v", resp.Result.Content[0].Text, err)
			}
			if got.State != tc.wantState || got.IdempotencyKey != "k-state" {
				t.Fatalf("edit_memory result = %+v, want state=%s", got, tc.wantState)
			}
			if tc.wantMessage != "" && !strings.Contains(got.Message, tc.wantMessage) {
				t.Fatalf("awaiting_person message = %q, want substring %q", got.Message, tc.wantMessage)
			}
			if tc.wantMessage == "" && got.Message != "" {
				t.Fatalf("saved result unexpectedly had message %q", got.Message)
			}
		})
	}
}
