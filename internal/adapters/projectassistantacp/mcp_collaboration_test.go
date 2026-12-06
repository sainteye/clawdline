package projectassistantacp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type mcpCollaborationFixture struct {
	mcpTestTools
	exchange pa.Exchange
}

func (m mcpCollaborationFixture) ListBots(context.Context, pa.BotDirectoryQuery) (pa.BotDirectoryPage, error) {
	return pa.BotDirectoryPage{}, nil
}

func (m mcpCollaborationFixture) MessageBot(_ context.Context, q pa.BotMessageRequest) (pa.Exchange, error) {
	if q.ReplyToExchangeID != "original" {
		return pa.Exchange{}, refusal(pa.Invalid, "reply_to_exchange")
	}
	return m.exchange, nil
}

func TestMessageBotWireReportsTheInputDelivery(t *testing.T) {
	for _, delivery := range []pa.BotMessageDelivery{pa.BotMessageNewExchange, pa.BotMessageQueuedInThread, pa.BotMessageSteered, pa.BotMessageSteerUnknown} {
		t.Run(string(delivery), func(t *testing.T) {
			x := pa.Exchange{ID: "original", Delivery: "queued", MessageDelivery: delivery}
			if delivery != pa.BotMessageNewExchange {
				x.SupplementTurnID = "supplement-turn"
			}
			f := newMCPFixture(t, mcpCollaborationFixture{exchange: x})
			f.initialize(t)
			code, body := f.post(t, mcpCall("message_bot", map[string]string{
				"idempotency_key": "stable", "target_bot_id": "recipient",
				"text": "Add a note.", "reply_to_exchange_id": "original",
			}), nil)
			var result struct {
				Result struct {
					IsError bool
					Content []struct{ Text string }
				}
			}
			if code != http.StatusOK || json.Unmarshal(body, &result) != nil || result.Result.IsError || len(result.Result.Content) != 1 {
				t.Fatalf("message_bot returned %d %s", code, body)
			}
			var got struct {
				ID               string
				Delivery         pa.BotMessageDelivery
				Reason           string
				SupplementTurnID string `json:"supplement_turn_id"`
			}
			reason := ""
			if delivery == pa.BotMessageNewExchange {
				reason = "original_finished"
			}
			if err := json.Unmarshal([]byte(result.Result.Content[0].Text), &got); err != nil || got.ID != x.ID ||
				got.Delivery != delivery || got.Reason != reason || got.SupplementTurnID != x.SupplementTurnID {
				t.Fatalf("message_bot result = %+v, %v", got, err)
			}
		})
	}
}

type mcpCollaborationErrFixture struct {
	mcpTestTools
	err error
}

func (m mcpCollaborationErrFixture) ListBots(context.Context, pa.BotDirectoryQuery) (pa.BotDirectoryPage, error) {
	return pa.BotDirectoryPage{}, nil
}

func (m mcpCollaborationErrFixture) MessageBot(context.Context, pa.BotMessageRequest) (pa.Exchange, error) {
	return pa.Exchange{}, m.err
}

func TestMessageBotRefusalIncludesFieldAndReason(t *testing.T) {
	for _, tc := range []struct {
		field       string
		code        pa.ErrorCode
		wantSnippet string
	}{
		{"reply_to_exchange_requester", pa.ScopeDenied, "omit reply_to_exchange_id"},
		{"reply_to_exchange_pair", pa.ScopeDenied, "omit reply_to_exchange_id"},
		{"reply_to_exchange", pa.NotFound, "omit reply_to_exchange_id"},
		{"reply_to_exchange_open", pa.ScopeDenied, "omit reply_to_exchange_id"},
		{"reply_to_exchange_waiting_person", pa.ScopeDenied, "omit reply_to_exchange_id"},
		{"supplement_routine_grant", pa.ScopeDenied, "omit reply_to_exchange_id"},
		{"routine_delegation_direct", pa.ScopeDenied, "both flags omitted"},
		{"bot_hops", pa.CapacityFull, "maximum Bot-to-Bot hop limit"},
		{"collaboration_project", pa.ScopeDenied, "list_bots"},
		{"bot_request_tools", pa.ScopeDenied, "handling another Bot's request"},
		{"exchange_supplement_steering", pa.OutcomeUnknown, "same idempotency_key and arguments"},
		{"exchange_supplement_receipt", pa.OutcomeUnknown, "same idempotency_key and arguments"},
		{"recipient_unknown", pa.OutcomeUnknown, "reconciles"},
		{"command", pa.IdempotencyConflict, "different arguments"},
		{"bot_outstanding", pa.CapacityFull, "in flight"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			f := newMCPFixture(t, mcpCollaborationErrFixture{err: refusal(tc.code, tc.field)})
			f.initialize(t)
			code, body := f.post(t, mcpCall("message_bot", map[string]string{
				"idempotency_key": "refused", "target_bot_id": "recipient",
				"text": "Hello.", "reply_to_exchange_id": "x1",
			}), nil)
			var resp struct {
				Result struct {
					IsError bool
					Content []struct{ Text string }
				}
			}
			if code != http.StatusOK || json.Unmarshal(body, &resp) != nil || !resp.Result.IsError || len(resp.Result.Content) != 1 {
				t.Fatalf("message_bot refusal returned %d %s", code, body)
			}
			var got struct {
				Code   string `json:"code"`
				Field  string `json:"field"`
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal([]byte(resp.Result.Content[0].Text), &got); err != nil {
				t.Fatalf("decode refusal %s: %v", resp.Result.Content[0].Text, err)
			}
			if got.Code != string(tc.code) || got.Field != tc.field || !strings.Contains(got.Reason, tc.wantSnippet) {
				t.Fatalf("message_bot refusal = %+v, want code=%s field=%s reason containing %q", got, tc.code, tc.field, tc.wantSnippet)
			}
		})
	}
	t.Run("malformed arguments", func(t *testing.T) {
		f := newMCPFixture(t, mcpCollaborationErrFixture{})
		f.initialize(t)
		code, body := f.post(t, mcpCall("message_bot", map[string]any{
			"idempotency_key": 123, "target_bot_id": "recipient", "text": "Hello.",
		}), nil)
		var resp struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if code != http.StatusOK || json.Unmarshal(body, &resp) != nil || !resp.Result.IsError || len(resp.Result.Content) != 1 {
			t.Fatalf("message_bot malformed args returned %d %s", code, body)
		}
		var got struct {
			Code   string `json:"code"`
			Field  string `json:"field"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal([]byte(resp.Result.Content[0].Text), &got); err != nil {
			t.Fatalf("decode refusal %s: %v", resp.Result.Content[0].Text, err)
		}
		if got.Code != string(pa.Invalid) || got.Field != "bot_message_arguments" || !strings.Contains(got.Reason, "idempotency_key") {
			t.Fatalf("malformed arguments refusal = %+v", got)
		}
	})
}
