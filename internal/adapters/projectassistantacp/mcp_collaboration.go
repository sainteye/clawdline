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
