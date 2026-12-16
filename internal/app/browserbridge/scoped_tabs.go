package browserbridge

import (
	"strings"
	"time"
)

// MaxScopedTabs bounds live and unsettled execution-owned opens per profile.
const MaxScopedTabs = 32

const (
	scopedOpenOp      = "open_scoped"
	scopedCloseOp     = "close_scoped"
	scopedClosePrefix = "cleanup-"
)

type scopedTab struct {
	Owner string `json:"owner"`
	Tab   int    `json:"tab,omitempty"`

	// After a daemon restart no execution owns the old lifetime.
	done     <-chan struct{}
	lastSent time.Time
}

func (s scopedTab) ended() bool {
	if s.done == nil {
		return true
	}
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// Poll writes the open identity before handing it to Chrome. The worker keeps
// the matching tab ID, so cleanup can find a tab even when its open reply was
// lost, or when it arrived after the execution ended.
func (b *Bridge) admitScopedOpen(info HostInfo, c Command) error {
	if info.ScopedTabs != "1" {
		return ExtensionReloadRequired
	}
	if b.stateErr != nil {
		return StateWriteFailed
	}
	open := 0
	for _, tab := range b.scopedTabs {
		if tab.Owner == c.conversation {
			open++
		}
	}
	if open >= MaxAgentTabs {
		return AgentTabsFull
	}
	if len(b.scopedTabs) >= MaxScopedTabs {
		return QueueFull
	}
	b.scopedTabs[c.ID] = scopedTab{Owner: c.conversation, done: c.lifetime.Done()}
	if b.saveTabs() != nil {
		delete(b.scopedTabs, c.ID)
		return StateWriteFailed
	}
	return nil
}

func (b *Bridge) canSendScopedCleanup(info HostInfo) bool {
	return info.ScopedTabs == "1" && !b.disabled && !b.stopped
}

func (b *Bridge) scopedCleanupReady(info HostInfo) bool {
	if !b.canSendScopedCleanup(info) {
		return false
	}
	for _, tab := range b.scopedTabs {
		if b.canCloseScopedTab(tab) {
			return true
		}
	}
	return false
}

func (b *Bridge) canCloseScopedTab(tab scopedTab) bool {
	return tab.ended() && !b.person[tab.Tab] && b.now().Sub(tab.lastSent) >= b.timeout
}

// A cleanup can be sent again after an uncertain delivery: Chrome resolves the
// original open identity, and a missing tab settles the same cleanup.
func (b *Bridge) appendScopedCleanup(info HostInfo, out []Command) []Command {
	if !b.canSendScopedCleanup(info) {
		return out
	}
	for id, tab := range b.scopedTabs {
		if len(out) >= MaxPendingCommands {
			break
		}
		if !b.canCloseScopedTab(tab) {
			continue
		}
		closeID := scopedClosePrefix + id
		if tab.Tab != 0 && b.owner[tab.Tab] == tab.Owner {
			b.closing[tab.Tab] = closeID
		}
		tab.lastSent = b.now()
		b.scopedTabs[id] = tab
		out = append(out, Command{ID: closeID, Op: scopedCloseOp, Scope: id})
	}
	return out
}

func (b *Bridge) scopedOpenID(owner string, tab int) string {
	for id, record := range b.scopedTabs {
		if record.Tab == tab && record.Owner == owner {
			return id
		}
	}
	return ""
}

func (b *Bridge) deliverScoped(r Result) (Result, bool, scopedTab, error) {
	id, automatic := strings.CutPrefix(r.ID, scopedClosePrefix)
	if tab, ok := b.scopedTabs[id]; ok {
		if !automatic {
			return b.deliverScopedOpen(r, id, tab)
		}
		return b.settleScopedClose(r, id, tab, true)
	}
	if !automatic {
		for id, tab := range b.scopedTabs {
			if tab.Tab != 0 && b.owner[tab.Tab] == tab.Owner && b.closing[tab.Tab] == r.ID {
				return b.settleScopedClose(r, id, tab, false)
			}
		}
	}
	return r, automatic, scopedTab{}, nil
}

func (b *Bridge) settleScopedClose(r Result, id string, tab scopedTab, automatic bool) (Result, bool, scopedTab, error) {
	owned := tab.Tab != 0 && b.owner[tab.Tab] == tab.Owner
	current, closingID, person, epoch := b.current[tab.Owner], b.closing[tab.Tab], b.person[tab.Tab], b.controlEpoch[tab.Tab]
	if !r.OK {
		if !automatic {
			delete(b.closing, tab.Tab)
			if b.saveTabs() != nil {
				b.closing[tab.Tab] = closingID
				return Result{ID: r.ID, Error: string(StateWriteFailed)}, true, scopedTab{}, StateWriteFailed
			}
		}
		return r, true, scopedTab{}, nil
	}
	if owned {
		b.forgetLocked(tab.Tab)
		if current == tab.Tab {
			for other, owner := range b.owner {
				if owner == tab.Owner && other > b.current[tab.Owner] {
					b.current[tab.Owner] = other
				}
			}
		}
	}
	unclaimed := b.opens.unclaimed[tab.Tab]
	if unclaimed == tab.Owner {
		delete(b.opens.unclaimed, tab.Tab)
	}
	delete(b.scopedTabs, id)
	if b.saveTabs() == nil {
		if automatic {
			return r, true, tab, nil
		}
		return r, true, scopedTab{}, nil
	}
	if unclaimed == tab.Owner {
		b.opens.unclaimed[tab.Tab] = unclaimed
	}
	b.scopedTabs[id] = tab
	if owned {
		b.owner[tab.Tab] = tab.Owner
		b.current[tab.Owner] = current
		b.closing[tab.Tab], b.person[tab.Tab], b.controlEpoch[tab.Tab] = closingID, person, epoch
	}
	return Result{ID: r.ID, Error: string(StateWriteFailed)}, true, scopedTab{}, StateWriteFailed
}

func (b *Bridge) deliverScopedOpen(r Result, id string, tab scopedTab) (Result, bool, scopedTab, error) {
	if !r.OK && r.OpenMissing && tab.Tab == 0 {
		delete(b.scopedTabs, id)
		if err := b.saveTabs(); err != nil {
			b.scopedTabs[id] = tab
			return Result{ID: r.ID, Error: string(StateWriteFailed)}, true, scopedTab{}, err
		}
	}
	if !r.OK || tab.Tab != 0 {
		return r, true, scopedTab{}, nil
	}
	if r.Tab <= 0 || b.owner[r.Tab] != "" || b.person[r.Tab] {
		return Result{ID: r.ID, Error: string(OtherSessionsTab)}, true, scopedTab{}, nil
	}
	previous := b.current[tab.Owner]
	tab.Tab = r.Tab
	b.scopedTabs[id] = tab
	b.owner[r.Tab], b.current[tab.Owner] = tab.Owner, r.Tab
	if !tab.lastSent.IsZero() {
		b.closing[r.Tab] = scopedClosePrefix + id
	}
	if b.saveTabs() == nil {
		return r, true, scopedTab{}, nil
	}
	b.forgetLocked(r.Tab)
	if previous != 0 {
		b.current[tab.Owner] = previous
	}
	tab.Tab = 0
	b.scopedTabs[id] = tab
	return Result{ID: r.ID, Error: string(StateWriteFailed)}, true, scopedTab{}, StateWriteFailed
}
