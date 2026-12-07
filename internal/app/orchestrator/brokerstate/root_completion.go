package brokerstate

import (
	"github.com/sainteye/clawdline/internal/domain/session"
)

func (r Reading) HasCurrentInventory() bool {
	freshness := r.Inventory.Observation.Freshness
	return !r.Inventory.ObservedAt.IsZero() && (freshness == "" || freshness == session.FreshnessCurrent)
}
