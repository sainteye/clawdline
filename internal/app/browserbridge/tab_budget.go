package browserbridge

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// MaxAgentTabs applies to each Session or Bot in its selected Chrome profile.
const MaxAgentTabs = 5

const DefaultOpenTabLimit = 16

type openTracking struct {
	pending   map[string]string
	sent      map[string]string
	unclaimed map[int]string
}

type tabOpenBudget struct {
	Owner string `json:"owner"`
	Tabs  []int  `json:"tabs"`
	Limit int    `json:"limit"`
}

// The worker counts actual tabs and remembers opens across worker restarts.
// The daemon supplies owned IDs from before the worker started tracking opens.
func (b *Bridge) setTabManagement(c *Command, info HostInfo) bool {
	if c.Op == "navigate" {
		c.AgentNavigation = info.ManagedTabs == "1"
		return c.AgentNavigation
	}
	if c.Op != "open" || (c.Person && info.OpenInventory != "1") {
		return true
	}
	if info.ManagedTabs != "1" {
		return false
	}
	tabs := []int{}
	for tab, owner := range b.owner {
		if owner == c.conversation && b.sharedTabs[tab] == 0 {
			tabs = append(tabs, tab)
		}
	}
	limit := MaxAgentTabs
	if c.Person {
		limit = 0
	}
	c.OpenBudget = &tabOpenBudget{Owner: c.conversation, Tabs: tabs, Limit: limit}
	return true
}

// AgentTabCount is the largest ownership count for one owner in one profile.
// The worker verifies which regular tabs still exist at open time.
func (h *Profiles) AgentTabCount() int {
	count := 0
	for _, bridge := range h.channels {
		count = max(count, bridge.agentTabCount())
	}
	return count
}

func (b *Bridge) agentTabCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	counts := map[string]int{}
	for tab, owner := range b.owner {
		if b.sharedTabs[tab] == 0 {
			counts[owner]++
		}
	}
	for _, opening := range b.scopedTabs {
		if opening.Tab == 0 {
			counts[opening.Owner]++
		}
	}
	biggest := 0
	for _, count := range counts {
		biggest = max(biggest, count)
	}
	return biggest
}

// OpenTabsFull reports the machine-wide count and the owners of its open tabs.
type OpenTabsFull struct {
	Open, Pending, Limit int
	Owners               []string
}

func (e *OpenTabsFull) Error() string {
	message := fmt.Sprintf("%d tabs are open (limit %d). Close unused tabs or raise the limit in Settings → Chrome.", e.Open, e.Limit)
	if e.Pending != 0 {
		message += fmt.Sprintf(" %d opens are awaiting confirmation.", e.Pending)
	}
	if len(e.Owners) != 0 {
		message += " Sessions and Bots with open tabs: " + strings.Join(e.Owners, ", ") + "."
	}
	return message
}

func (h *Profiles) SetOpenTabLimit(limit int) {
	h.mu.Lock()
	h.openTabLimit = limit
	h.mu.Unlock()
}

func (h *Profiles) effectiveOpenTabLimit() int {
	if h.openTabLimit > 0 {
		return h.openTabLimit
	}
	return DefaultOpenTabLimit
}

func (h *Profiles) checkOpenTabLimit() error {
	open, pending, owners := h.openTabCounts()
	limit := h.effectiveOpenTabLimit()
	if open+pending >= limit {
		return &OpenTabsFull{Open: open, Pending: pending, Limit: limit, Owners: owners}
	}
	return nil
}

func (h *Profiles) openTabCounts() (open, pending int, owners []string) {
	counts := map[string]int{}
	for _, b := range h.channels {
		b.mu.Lock()
		for tab, owner := range b.owner {
			if b.sharedTabs[tab] == 0 {
				open++
				counts[owner]++
			}
		}
		for _, owner := range b.opens.unclaimed {
			open++
			counts[owner]++
		}
		for id := range b.opens.pending {
			if _, scoped := b.scopedTabs[id]; !scoped {
				pending++
			}
		}
		for _, opening := range b.scopedTabs {
			if opening.Tab == 0 {
				pending++
			}
		}
		b.mu.Unlock()
	}
	for owner, count := range counts {
		owners = append(owners, fmt.Sprintf("%s (%d)", owner, count))
	}
	sort.Strings(owners)
	return
}

func (h *Profiles) OpenTabUsage() (count, limit int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	open, _, _ := h.openTabCounts()
	return open, h.effectiveOpenTabLimit()
}

// RefreshOpenTabs reconciles owned IDs against connected Chrome profiles.
func (h *Profiles) RefreshOpenTabs(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var probes sync.WaitGroup
	for _, b := range h.channels {
		if status := b.Status(); status.Connected && status.Host.TabGroups == "1" {
			probes.Go(func() { _ = b.ForgetClosedTabs(ctx) })
		}
	}
	probes.Wait()
}

func (h *Profiles) refreshIfFull(ctx context.Context) {
	h.mu.Lock()
	full := h.checkOpenTabLimit() != nil
	h.mu.Unlock()
	if full {
		h.RefreshOpenTabs(ctx)
	}
}

func (b *Bridge) admitManagedOpen(c Command) bool {
	if c.Op != "open" || c.OpenBudget == nil {
		return true
	}
	b.opens.sent[c.ID] = c.conversation
	if b.saveTabs() == nil {
		return true
	}
	delete(b.opens.sent, c.ID)
	b.withheld[c.ID] = true
	select {
	case b.waiting[c.ID] <- Result{ID: c.ID, Error: string(StateWriteFailed)}:
	default:
	}
	return false
}

func (b *Bridge) settleOpenLocked(r Result, scoped bool) error {
	owner, pending := b.opens.pending[r.ID]
	if !pending || (b.opens.sent[r.ID] != "" && b.host.OpenInventory == "1" && !r.OK && !r.OpenMissing) {
		return nil
	}
	if !scoped && r.OK && r.Tab > 0 {
		b.opens.unclaimed[r.Tab] = owner
	}
	delete(b.opens.pending, r.ID)
	delete(b.opens.sent, r.ID)
	return b.saveTabs()
}

// The worker answers zero for a settled absence, a tab ID for a live open,
// and omits IDs whose create operation still has an uncertain outcome.
func (b *Bridge) reconcileOpenAttemptsLocked(asked map[string]bool, observed map[string]int) (changed bool) {
	for id, scoped := range asked {
		tab, known := observed[id]
		if !known || tab < 0 {
			continue
		}
		if scoped {
			attempt, ok := b.scopedTabs[id]
			if ok && attempt.Tab == 0 && tab == 0 {
				delete(b.scopedTabs, id)
				changed = true
			}
			if ok && attempt.Tab == 0 && tab != 0 {
				// Its caller already failed. Close it by command identity.
				attempt.done, attempt.Tab = nil, tab
				b.opens.unclaimed[tab] = attempt.Owner
				b.scopedTabs[id] = attempt
				changed = true
				b.signal()
			}
			continue
		}
		if owner, pending := b.opens.sent[id]; pending {
			if tab != 0 && b.owner[tab] == "" {
				b.opens.unclaimed[tab] = owner
			}
			delete(b.opens.pending, id)
			delete(b.opens.sent, id)
			changed = true
		}
	}
	return changed
}
