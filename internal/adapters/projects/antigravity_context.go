package projects

import (
	"encoding/json"

	"github.com/sainteye/clawdline/internal/domain/project"
)

var ErrSquadContextUnavailable = project.ErrSquadContextUnavailable

type AntigravityContext = project.AntigravityContext

func PrepareAntigravityContext(promptPath, prompt, memory, language string) (AntigravityContext, error) {
	return project.PrepareAntigravityContext(promptPath, prompt, memory, language)
}

func PrepareAntigravityContextWithExplanations(promptPath, prompt, memory, language string, explainSteps *bool) (AntigravityContext, error) {
	return project.PrepareAntigravityContextWithExplanations(promptPath, prompt, memory, language, explainSteps)
}

func PrepareAntigravityContextForAudience(promptPath, prompt, memory, language string, explainSteps *bool, audience LaunchAudience) (AntigravityContext, error) {
	return project.PrepareAntigravityContextForAudience(promptPath, prompt, memory, language, explainSteps, audience)
}

func RestoreAntigravityContext(document []byte, digest string) (AntigravityContext, error) {
	return project.RestoreAntigravityContext(document, digest)
}

// AntigravityContextResponse composes with P2 ObserverResponse after local
// process/capability verification. Only PreInvocation injects, which also runs
// on exact resume. The root must persist a per-launch/process/conversation
// delivery receipt and suppress duplicate event execution before calling this.
// A response is prepared delivery, not proof the model loaded the context.
func AntigravityContextResponse(c AntigravityContext, event string, observer json.RawMessage) (json.RawMessage, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	var response map[string]json.RawMessage
	if err := json.Unmarshal(observer, &response); err != nil || response == nil {
		return nil, ErrSquadContextUnavailable
	}
	if _, exists := response["injectSteps"]; exists {
		return nil, ErrSquadContextUnavailable
	}
	if event != "PreInvocation" || c.Instructions() == "" {
		return observer, nil
	}
	step := map[string]any{"systemMessage": map[string]string{"systemMessage": c.Instructions()}}
	encoded, err := json.Marshal([]any{step})
	if err != nil {
		return nil, err
	}
	response["injectSteps"] = encoded
	return json.Marshal(response)
}
