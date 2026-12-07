package model

// IsTaskID is the id shape the protocol accepts: 36 characters of lowercase
// hex and hyphens. It is deliberately not a UUID parse — the Swift app accepts
// this alphabet, and an id it minted must not be refused here.
func IsTaskID(v string) bool {
	if len(v) != 36 {
		return false
	}
	for _, r := range v {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || r == '-') {
			return false
		}
	}
	return true
}
