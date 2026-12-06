package projectassistantacp

import (
	"context"
	"encoding/json"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type botMessageResult struct {
	pa.Exchange
	Delivery         pa.BotMessageDelivery `json:"delivery"`
	SupplementTurnID string                `json:"supplement_turn_id,omitempty"`
	Reason           string                `json:"reason,omitempty"`
}

func (s *ownedMCPServer) messageBotTool(ctx context.Context, arguments json.RawMessage) (botMessageResult, error) {
	tools, ok := s.tools.(app.CollaborationTools)
	if !ok {
		return botMessageResult{}, refusal(pa.Unsupported, "collaboration_tools")
	}
	var q pa.BotMessageRequest
	if mcpDecode(arguments, &q) != nil {
		return botMessageResult{}, refusal(pa.Invalid, "bot_message_arguments")
	}
	x, err := tools.MessageBot(ctx, q)
	if err != nil {
		return botMessageResult{}, err
	}
	result := botMessageResult{Exchange: x, Delivery: x.MessageDelivery, SupplementTurnID: x.SupplementTurnID}
	if q.ReplyToExchangeID != "" && x.MessageDelivery == pa.BotMessageNewExchange {
		result.Reason = "original_finished"
	}
	return result, nil
}

func messageBotRefusalReason(code, field string) string {
	switch field {
	case "bot_message_arguments":
		return "Invalid message_bot arguments. Provide string idempotency_key, target_bot_id, and text (optional string title, reply_to_exchange_id, and boolean create_routine/pause_routines) with no unknown fields."
	case "bot_request":
		return "message_bot requires non-empty idempotency_key, target_bot_id, and valid UTF-8 text."
	case "bot_request_title":
		return "title must be a single line of printable text within the title length limit."
	case "bot_request_bytes":
		return "The request text exceeds Clawdline's Bot request size limit. Shorten the message or split it into focused requests."
	case "bot_hops":
		return "This conversation chain reached the maximum Bot-to-Bot hop limit. Return your result or ask the user to continue."
	case "bot_outstanding", "bot_sender_outstanding":
		return "Too many Bot requests are currently in flight. Wait for existing exchanges to finish before sending another request."
	case "exchange_supplement_queue":
		return "The open exchange's supplement queue is full. Wait for it to finish, or omit reply_to_exchange_id to send a new request."
	case "exchange_supplement_steering", "exchange_supplement_receipt", "exchange_supplement_turn", "exchange_supplement_admission":
		return "The supplement's delivery outcome is not yet confirmed and the recipient may already have received it. Do not send again with a new idempotency_key; retry with the same idempotency_key and arguments to read the settled result."
	case "recipient_unknown":
		return "The recipient Bot has an unresolved turn with an unknown outcome. Wait until the user reconciles that Bot's chat before sending another request."
	case "command":
		if code == string(pa.IdempotencyConflict) {
			return "This idempotency_key was already used with different arguments. Reuse the original arguments to read that receipt, or use a new idempotency_key for a different message."
		}
	case "reply_to_exchange":
		return "No exchange with that reply_to_exchange_id was found. Check the exchange id, or omit reply_to_exchange_id to send a new request."
	case "reply_to_exchange_pair":
		return "reply_to_exchange_id must belong to an exchange between this Bot and target_bot_id in their current conversations and Projects. Check target_bot_id and the exchange id, or omit reply_to_exchange_id to send a new request."
	case "reply_to_exchange_requester":
		return "Only the original requester can supplement an exchange that is still open or waiting for the user. Wait until that exchange finishes before replying with reply_to_exchange_id, or omit reply_to_exchange_id to send a new request."
	case "reply_to_exchange_open":
		return "That exchange is still open. Wait until it finishes before starting a new exchange with reply_to_exchange_id, or omit reply_to_exchange_id to send a new request."
	case "reply_to_exchange_waiting_person":
		return "That exchange is still waiting for the user's decision. Wait until the user answers and the exchange finishes, or omit reply_to_exchange_id to send a new request."
	case "supplement_routine_grant":
		return "A supplement to an open exchange cannot set create_routine or pause_routines. Wait until the exchange finishes, or omit reply_to_exchange_id to send a new request."
	case "routine_delegation_direct":
		return "create_routine and pause_routines are allowed only during a direct turn from the user. Send the request with both flags omitted, or wait for the user's explicit instruction in a direct turn. / 只有使用者直接開啟的回合可以使用 create_routine 或 pause_routines。請省略這兩個旗標後送出，或等使用者在直接對話中明確指示。"
	case "collaboration_project", "exchange_project", "exchange_admission":
		return "This Bot is not allowed to message target_bot_id in this turn. Check list_bots for eligible targets, or ask the user to relay the message."
	case "bot_request_tools":
		return "message_bot is unavailable while handling another Bot's request from a different machine. Return your final answer to the requesting Bot. / 處理跨機器 Bot 請求時無法使用 message_bot。請把結果寫進給原請求 Bot 的最終回覆。"
	case "exchange_supplement_scope", "exchange_supplement_worker", "exchange_supplement":
		return "The open exchange can no longer accept a supplement in its original thread. Omit reply_to_exchange_id to send a new request."
	case "collaboration_turn", "collaboration_binding":
		return "This turn is no longer active for Bot collaboration. End the turn and retry from a new turn if needed."
	case "exchange_bot":
		return "The sender or recipient Bot changed concurrently. Retry with the same idempotency_key and arguments."
	case "bot":
		return "The target Bot could not be found. Call list_bots to find an eligible target_bot_id."
	case "collaboration", "collaboration_tools":
		return "Bot-to-Bot messaging is not available in this session."
	}
	switch code {
	case string(pa.OutcomeUnknown):
		return "The message outcome is unknown and may already have been admitted. Do not send again with a new idempotency_key; retry with the same idempotency_key and arguments."
	case string(pa.IdempotencyConflict):
		return "This idempotency_key was already used with different arguments. Reuse the original arguments to read that receipt, or use a new idempotency_key for a different message."
	case string(pa.NotFound):
		return "The referenced Bot or exchange was not found. Check target_bot_id with list_bots or omit reply_to_exchange_id to send a new request."
	case string(pa.Invalid):
		return "Check the message_bot arguments and try again."
	case string(pa.CapacityFull):
		return "Bot messaging is at capacity. Wait for in-flight requests to finish or shorten the request text."
	case string(pa.ScopeDenied):
		return "This Bot is not permitted to send that message in this turn. Check list_bots, omit reply_to_exchange_id to send a new request, or ask the user to relay it."
	default:
		return "message_bot could not be completed in this turn. Check the error code and field before retrying."
	}
}
