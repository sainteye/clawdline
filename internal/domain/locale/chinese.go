package locale

import (
	"strings"
)

// ScriptOf is "Hant" or "Hans" for a Chinese tag. A bare `zh` is Simplified,
// which is what CLDR's likely subtags make of it and what whisper does anyway.
func ScriptOf(tag string) string {
	if WantsTraditional(tag) {
		return "Hant"
	}
	return "Hans"
}

// WantsTraditional is whether this language tag asks for Traditional
// characters. A script subtag is the answer when the tag has one — `zh-Hans-HK`
// is Simplified written in Hong Kong — and the region is the answer when not.
func WantsTraditional(tag string) bool {
	lower := strings.ToLower(tag)
	if !strings.HasPrefix(lower, "zh") || strings.Contains(lower, "hans") {
		return false
	}
	for _, mark := range []string{"tw", "hk", "hant", "mo"} {
		if strings.Contains(lower, mark) {
			return true
		}
	}
	return false
}
