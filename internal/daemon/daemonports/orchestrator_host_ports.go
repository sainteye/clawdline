package daemonports

import (
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// AgentLanguage reads the machine-wide default reply language for Agents.
func AgentLanguage(dir string) string {
	values, err := nextconfig.Open(dir).Read()
	if err == nil {
		if lang, ok := values.String("language"); ok && lang != "" {
			return lang
		}
	}
	// Keep the pre-localization authoring fallback independently of product
	// copy. A new English UI default is not an instruction to existing agents.
	return httptransport.AgentVoiceFallbackLanguage
}
