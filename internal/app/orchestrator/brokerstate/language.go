package brokerstate

import (
	"context"
	"strings"
	"unicode"

	"github.com/sainteye/clawdline/internal/domain/project"
)

// DisplayLanguage follows the same answers as dictation: Clawdline's setting,
// the machine-language reader, then the catalog this daemon was given. It is
// read at notification time so changing language needs no daemon restart.
func (b *SessionHost) DisplayLanguage() string {
	setting := ""
	var machine []string
	if b.Settings != nil {
		setting = b.Settings.LanguageSetting()
		machine = b.Settings.MachineLanguages(context.Background())
	}
	return DisplayLanguage(setting, machine, b.Language)
}

// ProductLanguage is only for daemon-authored notifications. It never enters
// SessionLanguage or dictation's voice-language selection.
func (b *SessionHost) ProductLanguage() string {
	if b.Settings == nil {
		return "en"
	}
	if lang := strings.TrimSpace(b.Settings.ProductLanguage()); lang != "" {
		return lang
	}
	return "en"
}

func usableLanguageTag(tag string) bool {
	t := strings.TrimSpace(tag)
	if i := strings.IndexAny(t, ".@"); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	t = strings.ReplaceAll(t, "_", "-")
	if t == "" || strings.EqualFold(t, "auto") {
		return false
	}
	lower := strings.ToLower(t)
	if lower == "c" || lower == "posix" {
		return false
	}
	return unicode.IsLetter(rune(t[0]))
}

func DisplayLanguage(setting string, machine []string, catalog string) string {
	if usableLanguageTag(setting) {
		return setting
	}
	for _, tag := range machine {
		if usableLanguageTag(tag) {
			return tag
		}
	}
	if fallback := strings.TrimSpace(catalog); usableLanguageTag(fallback) {
		return fallback
	}
	return "zh-Hant"
}

// SessionLanguage is the language instruction a session opened with assistant
// is launched with. Claude gets its response language unless the person chose
// one in Claude Code's own settings; Codex gets the locale for the narrower
// Board-item instruction. Read at every launch, so changing it restarts nothing.
func (b *SessionHost) SessionLanguage(assistant string) string {
	switch assistant {
	case project.AssistantClaude:
		if b.claudeSetsLanguage() {
			return ""
		}
		return project.ClaudeLanguage(b.DisplayLanguage())
	case project.AssistantCodex, project.AssistantAntigravity, project.AssistantGrok:
		return project.CodexBoardLanguage(b.DisplayLanguage())
	}
	return ""
}
