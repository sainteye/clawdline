package browserbridge

// MaxAgentTabs applies to each Session or Bot in its selected Chrome profile.
const MaxAgentTabs = 5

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
	if c.Op != "open" || c.Person {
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
	c.OpenBudget = &tabOpenBudget{Owner: c.conversation, Tabs: tabs, Limit: MaxAgentTabs}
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
