package project

import (
	"strings"

	"github.com/sainteye/clawdline/internal/domain/locale"
)

// claudeLanguages is the closed list of names a launch line may carry, by the
// primary subtag of a BCP 47 tag. English is absent because it is what Claude
// Code already does; a language not on the list is left to Claude Code rather
// than spelled into a command line from free text.
var claudeLanguages = map[string]string{
	"ja": "Japanese (日本語)",
	"ko": "Korean (한국어)",
	"fr": "French (français)",
	"de": "German (Deutsch)",
	"es": "Spanish (español)",
	"pt": "Portuguese (português)",
	"it": "Italian (italiano)",
}

const claudeTraditionalChinese = "Traditional Chinese (繁體中文)"

const claudeSimplifiedChinese = "Simplified Chinese (简体中文)"

// ClaudeLanguage is the value Claude Code's `language` setting is given for a
// BCP 47 tag or POSIX locale, or "" when the session should be left as it is.
// A Chinese tag is split by script as dictation splits it (locale.ScriptOf).
func ClaudeLanguage(tag string) string {
	t := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(tag), "_", "-"))
	primary, _, _ := strings.Cut(t, "-")
	if i := strings.IndexAny(primary, ".@"); i >= 0 {
		primary = primary[:i]
	}
	if primary == "zh" {
		if locale.ScriptOf(t) == "Hant" {
			return claudeTraditionalChinese
		}
		return claudeSimplifiedChinese
	}
	return claudeLanguages[primary]
}

// KnownClaudeLanguage is whether name is one ClaudeLanguage answers.
func KnownClaudeLanguage(name string) bool {
	if name == claudeTraditionalChinese || name == claudeSimplifiedChinese {
		return true
	}
	for _, v := range claudeLanguages {
		if v == name {
			return true
		}
	}
	return false
}
