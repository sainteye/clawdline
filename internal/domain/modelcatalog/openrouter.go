package modelcatalog

import (
	"errors"
	"strings"
)

var ErrOpenRouterKeyMissing = errors.New("openrouter_key_missing")

// The catalog and launch routes use slugs. Only the Codex provider sees the
// full OpenRouter id, where a slash belongs to the name, not the effort.
type RouterModel struct {
	Slug, ID, Name string
}

var RouterModels = []RouterModel{
	{"openrouter-glm-5.3-flash", "z-ai/glm-5.3-flash", "GLM 5.3 Flash"},
	{"openrouter-glm-5.4", "z-ai/glm-5.4", "GLM 5.4"},
	{"openrouter-deepseek-v4.1-flash", "deepseek/deepseek-v4.1-flash", "DeepSeek V4.1 Flash"},
}

func RouterChoice(value string) (RouterModel, bool) {
	slug, _, _ := strings.Cut(value, "/")
	for _, m := range RouterModels {
		if m.Slug == slug {
			return m, true
		}
	}
	return RouterModel{}, false
}
