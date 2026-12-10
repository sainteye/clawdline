package browserbridge

import "encoding/json"

// A separate host event allows a delayed popup or a tab the person moves into
// a group to appear in the conversation even with no command in flight.
type tabGroupChange struct {
	Tab    int  `json:"tab"`
	Anchor int  `json:"anchor"`
	Joined bool `json:"joined"`
	Source int  `json:"source,omitempty"`
}

func (b *Bridge) applyTabGroupChange(change tabGroupChange) error {
	tab, anchor := change.Tab, change.Anchor
	if tab <= 0 || anchor <= 0 || tab == anchor {
		return BadRequest
	}
	var changedOwner, action string
	defer func() {
		if changedOwner != "" {
			b.record(changedOwner, action, tab, "", Result{OK: true})
		}
	}()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stateErr != nil {
		return StateWriteFailed
	}
	owner := b.owner[anchor]
	if change.Joined {
		if !b.hostConnected() || b.host.TabGroups != "1" || b.disabled || b.stopped ||
			owner == "" || b.closing[anchor] != "" || b.sharedTabs[anchor] != 0 ||
			b.scopedOpenID(owner, anchor) != "" || (b.owner[tab] != "" && b.sharedTabs[tab] != anchor) ||
			(b.owner[tab] == "" && b.person[tab]) {
			return nil
		}
		source, previous := change.Source, b.current[owner]
		if source != 0 && (source == tab || b.owner[source] != owner || (source != anchor && b.sharedTabs[source] != anchor)) {
			return nil
		}
		follow := source != 0 && previous == source && !b.person[source] && !b.person[tab]
		joined := b.owner[tab] == ""
		if !joined && !follow {
			return nil
		}
		if joined {
			b.owner[tab], b.sharedTabs[tab] = owner, anchor
		}
		if follow {
			b.current[owner] = tab
		}
		if err := b.saveTabs(); err != nil {
			if joined {
				delete(b.owner, tab)
				delete(b.sharedTabs, tab)
			}
			b.current[owner] = previous
			return StateWriteFailed
		}
		if joined {
			changedOwner, action = owner, "share"
		}
		return nil
	}
	if b.sharedTabs[tab] != anchor {
		return nil
	}
	// A queued upload can be cancelled. A dispatched upload still owes its
	// receipt even after the tab has left the group.
	upload := b.uploadSent[tab]
	owner, current, person, epoch := b.owner[tab], b.current[b.owner[tab]], b.person[tab], b.controlEpoch[tab]
	b.forgetLocked(tab)
	if upload != "" {
		b.uploadSent[tab] = upload
	}
	if err := b.saveTabs(); err != nil {
		b.owner[tab], b.sharedTabs[tab], b.current[owner] = owner, anchor, current
		b.person[tab], b.controlEpoch[tab] = person, epoch
		return StateWriteFailed
	}
	changedOwner, action = owner, "unshare"
	return nil
}

func (b *Bridge) scopeTabGroupCommand(c *Command) {
	if c.Op == "tabs" && c.conversation != "" {
		allowed := map[int]int{}
		for tab, owner := range b.owner {
			if owner == c.conversation && !b.person[tab] && b.closing[tab] == "" {
				allowed[tab] = b.sharedTabs[tab]
			}
		}
		c.Op = "owned_tabs"
		c.Args, _ = json.Marshal(allowed)
		return
	}
	c.CreateGroup = c.Op == "open" || (c.GroupAnchor == 0 && c.lifetime == nil && !c.Person &&
		c.Op != "close" && c.Op != "release" && c.Tab != 0 &&
		b.owner[c.Tab] == c.conversation && b.scopedOpenID(c.conversation, c.Tab) == "")
}

// A popup's event can arrive before the click that opened it replies.
func (b *Bridge) followedPopup(owner string, c Command, currentAtStart int) bool {
	current := b.current[owner]
	if (c.Op != "click" && c.Op != "key") || c.Tab != currentAtStart || current == currentAtStart {
		return false
	}
	anchor := c.GroupAnchor
	if anchor == 0 {
		anchor = c.Tab
	}
	return b.sharedTabs[current] == anchor
}
