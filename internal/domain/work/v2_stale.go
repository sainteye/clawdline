package work

import "time"

// ConditionStale marks an actively executing item that has gone without progress
// for at least ImplementingStaleSecondsLimit.
const ConditionStale Condition = "stale"

// ImplementingStaleSecondsLimit is how long an actively executing Board item may
// go without progress before it is surfaced as stale under Needs attention.
// It matches Clawdline's existing three-quiet-days convention (ClosureAsk).
const ImplementingStaleSecondsLimit = 3 * 24 * 60 * 60

// OwnerLiveness describes the live state of an item's owning Session as observed
// by the daemon's current session inventory.
type OwnerLiveness uint8

const (
	OwnerUnknown OwnerLiveness = iota
	OwnerWorking
	OwnerIdle
	OwnerEnded
)

// EffectiveCondition derives the live attention condition and stale-day count
// for an item on read without mutating stored updated_at. It avoids false alarms
// for terminal items, plans, unassigned items, items waiting on the person,
// deliberately blocked/paused items, and items whose owning Session is actively
// working right now.
func EffectiveCondition(item ItemV2, owner OwnerLiveness, now time.Time) (Condition, int64) {
	if item.Phase.Terminal() || item.Planning() || item.Phase == PhaseCreated || item.Phase == PhaseAssigning {
		return item.Condition, 0
	}
	if item.Condition != "" || item.DecisionID != "" || item.UserAction != "" {
		return item.Condition, 0
	}
	var staleDays int64
	executing := item.Phase == PhaseImplementing || item.Phase == PhaseVerifying ||
		item.Phase == PhaseMerging || item.Phase == PhaseDeploying
	if executing && owner != OwnerWorking && !item.UpdatedAt.IsZero() && now.After(item.UpdatedAt) {
		elapsed := now.Sub(item.UpdatedAt)
		if elapsed >= time.Duration(ImplementingStaleSecondsLimit)*time.Second {
			staleDays = int64(elapsed / (24 * time.Hour))
		}
	}
	if item.OwnerSession != "" && owner == OwnerEnded {
		return ConditionOwnerOffline, staleDays
	}
	if staleDays > 0 {
		return ConditionStale, staleDays
	}
	return "", 0
}
