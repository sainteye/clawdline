package brokerstate

import (
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
)

type Relayed = outboxsvc.Relayed

func IsLowercaseUUID(v string) bool {
	if len(v) != 36 {
		return false
	}
	want := []int{8, 4, 4, 4, 12}
	groups := strings.Split(v, "-")
	if len(groups) != len(want) {
		return false
	}
	for i, g := range groups {
		if len(g) != want[i] {
			return false
		}
		for _, r := range g {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
				return false
			}
		}
	}
	return true
}
