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

func messageBotRefusalReason(field string) string {
	switch field {
	case "reply_to_exchange":
		return "No exchange with that reply_to_exchange_id was found. Check the exchange id, or omit reply_to_exchange_id to send a new request."
	case "reply_to_exchange_pair":
		return "reply_to_exchange_id must belong to an exchange between this Bot and target_bot_id. Check target_bot_id and the exchange id, or omit reply_to_exchange_id to send a new request."
	case "reply_to_exchange_requester":
		return "Only the original requester can supplement an exchange that is still open or waiting for the user. Wait until that exchange finishes before replying with reply_to_exchange_id, or omit reply_to_exchange_id to send a new request."
	case "reply_to_exchange_open":
		return "That exchange is still open. Wait until it finishes before starting a new exchange with reply_to_exchange_id, or omit reply_to_exchange_id to send a new request."
	case "reply_to_exchange_waiting_person":
		return "That exchange is still waiting for the user's decision. Wait until the user answers and the exchange finishes, or omit reply_to_exchange_id to send a new request."
	case "supplement_routine_grant":
		return "A supplement to an open exchange cannot set create_routine or pause_routines. Wait until the exchange finishes, or omit reply_to_exchange_id to send a new request."
	case "routine_delegation_direct":
		return "create_routine and pause_routines are allowed only during a direct turn from the user."
	case "collaboration_project", "exchange_project":
		return "This Bot is not allowed to message target_bot_id in this turn. Check list_bots for eligible targets, or ask the user to relay the message."
	case "bot_request_tools":
		return "message_bot cannot be called while handling another Bot's request. Return your answer to the requesting Bot or ask the user to follow up."
	case "exchange_supplement_scope", "exchange_supplement_worker":
		return "The open exchange can no longer accept a supplement in its original thread. Omit reply_to_exchange_id to send a new request."
	default:
		return ""
	}
}
