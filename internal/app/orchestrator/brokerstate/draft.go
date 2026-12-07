package brokerstate

import (
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
)

// IsTaskID reports whether a task identifier has its wire spelling.
func IsTaskID(v string) bool { return model.IsTaskID(v) }

// Truncate cuts to a rune count, never to a byte count: cutting UTF-8 by bytes
// produces a replacement character in somebody's title.
func Truncate(v string, limit int) string {
	if utf8.RuneCountInString(v) <= limit {
		return v
	}
	runes := []rune(v)
	return string(runes[:limit])
}
