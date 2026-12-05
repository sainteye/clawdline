package nextconfig

import "github.com/sainteye/clawdline/internal/productcopy"

// ResolveProductLanguage applies the same script-first aliases as the browser
// resolver. Unknown and ambiguous Chinese tags safely choose English.
func ResolveProductLanguage(tag string) string {
	return productcopy.ResolveLanguage(tag)
}

// ValidProductLanguageTag accepts language tags and the old POSIX underscore
// spelling without relaxing the unrelated voice-language setting validator.
func ValidProductLanguageTag(tag string) bool {
	return productcopy.ValidLanguageTag(tag)
}
