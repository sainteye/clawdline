package orchestrator

import "github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"

type botCompletedPush = botsvc.BotMessagePush
type botDecisionPush = botsvc.BotDecisionPush

func botReplyPushPreview(text string) string {
	return botsvc.BotReplyPushPreview(text, MaxBotDecisionPushRunes)
}
