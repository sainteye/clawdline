package workv2

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

type workV2StepCountsWire = workv2.StepCountsWire

// ItemProjector captures one Project and Session reading for projecting a set of items.
func (s *workCore) ItemProjector(ctx context.Context) func(app.WorkV2View) workV2ItemWire {
	inv := s.runtime.LiveProjectSessions(ctx)
	catalog := s.runtime.ProjectCatalog(inv)
	now := time.Now()
	if clock := s.workV2().Now; clock != nil {
		now = clock()
	}
	liveOwners := liveOwnersOf(inv)
	return func(v app.WorkV2View) workV2ItemWire {
		return s.workV2ItemWithSessions(catalog, inv, liveOwners, now, v)
	}
}

func liveOwnersOf(inv session.Inventory) map[string]work.OwnerLiveness {
	liveOwners := make(map[string]work.OwnerLiveness, len(inv.Sessions))
	for _, sess := range inv.Sessions {
		if sess.ConversationID == "" {
			continue
		}
		if sess.State == session.StateWorking {
			liveOwners[sess.ConversationID] = work.OwnerWorking
		} else if liveOwners[sess.ConversationID] != work.OwnerWorking {
			liveOwners[sess.ConversationID] = work.OwnerIdle
		}
	}
	return liveOwners
}

func ownerLivenessFor(item work.ItemV2, inv session.Inventory, liveOwners map[string]work.OwnerLiveness, now time.Time) work.OwnerLiveness {
	if item.OwnerSession == "" {
		return work.OwnerUnknown
	}
	if state, ok := liveOwners[item.OwnerSession]; ok {
		return state
	}
	// Only call an owning Session ended when the inventory scan was complete
	// and observed after the item's latest update (or at least a minute later),
	// so a freshly assigned Session is never flashed as offline before its first scan.
	if inv.Complete && !inv.ObservedAt.IsZero() && !item.UpdatedAt.IsZero() && (inv.ObservedAt.After(item.UpdatedAt) || now.Sub(item.UpdatedAt) >= time.Minute) {
		return work.OwnerEnded
	}
	return work.OwnerUnknown
}
