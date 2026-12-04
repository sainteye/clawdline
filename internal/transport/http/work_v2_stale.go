package http

import (
	"context"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type workV2StepCountsWire struct {
	Total     int `json:"total"`
	Done      int `json:"done"`
	Open      int `json:"open"`
	Cancelled int `json:"cancelled"`
}

// workV2ProjectsFrom builds the Project catalog from an already-read session
// inventory so a Board page scans terminals once instead of twice.
func (s *Server) workV2ProjectsFrom(inv session.Inventory) workV2ProjectCatalog {
	cwds := make([]string, 0, len(inv.Sessions))
	for _, l := range inv.Sessions {
		cwds = append(cwds, l.CWD)
	}
	out := workV2ProjectCatalog{}
	for _, p := range s.projectReaders().places.List(cwds, 40) {
		canonical := filepath.Clean(p.Path)
		if p.ProjectKey != "" {
			canonical = p.ProjectKey
		}
		if projects.MayInspectInBackground(p.Path) {
			var ok bool
			canonical, ok = projects.CanonicalProjectKey(p.Path)
			if !ok {
				continue
			}
		}
		label := p.Label
		if label == "" {
			label = filepath.Base(canonical)
		}
		mark := icon.Generated(canonical)
		if s.icons != nil {
			mark = s.icons.For(canonical)
		}
		out[p.ID] = workV2ProjectWire{ID: p.ID, Label: label, Path: canonical,
			Icon: wireIcon(mark), Available: true}
	}
	return out
}

func (s *Server) workV2ItemProjector(ctx context.Context) func(app.WorkV2View) workV2ItemWire {
	inv := s.liveProjectSessions(ctx)
	catalog := s.workV2ProjectsFrom(inv)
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
