package dispatchsvc

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// ComposerReady reports whether a screen shows an input line ready for text.
func ComposerReady(screen string, assistant session.Assistant) bool {
	if assistant == session.AssistantGrok {
		return false
	}
	if assistant == session.AssistantAntigravity {
		return session.ReadAntigravityScreen(screen, false).Kind == session.AntigravityIdle
	}
	caret, furnished, _ := brokerstate.ReadComposerDetails(screen, assistant)
	return caret && furnished
}
