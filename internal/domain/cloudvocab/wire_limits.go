package cloudvocab

import (
	"regexp"
	"strings"
)

// Shared HTTP/Cloud wire headers and identifier validators so internal/app/cloudops
// and internal/transport/http enforce one definition rather than duplicate copies.
const (
	ActorHeader = "X-Clawdline-Actor"
	ActorDevice = "device"
)

var usageIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,199}$`)

// ValidUsageID reports whether s is a valid usage identifier (conversation, task, or item ID):
// letters, digits, '-', '_', '.', starting with a letter or digit, at most 200 bytes, and never "..".
func ValidUsageID(s string) bool {
	return usageIDPattern.MatchString(s) && !strings.Contains(s, "..")
}

// ValidScheduleWebhookHookID reports whether s is a valid schedule webhook hook ID (`swh_` + 26 base32 chars).
func ValidScheduleWebhookHookID(s string) bool {
	if len(s) != 30 || !strings.HasPrefix(s, "swh_") {
		return false
	}
	for _, r := range s[4:] {
		if !strings.ContainsRune("0123456789abcdefghjkmnpqrstvwxyz", r) {
			return false
		}
	}
	return true
}
