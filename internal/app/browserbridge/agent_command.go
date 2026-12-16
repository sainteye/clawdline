package browserbridge

import (
	"context"
	"encoding/json"
	"sync"
)

type commandTabState struct {
	owner                                    string
	stopEpoch, controlEpoch, permissionEpoch uint64
}

// Do runs one agent command and waits for the extension's answer.
func (b *Bridge) Do(ctx context.Context, conversation, op string, args json.RawMessage) (json.RawMessage, error) {
	return b.do(ctx, conversation, op, args, nil, false)
}

// DoWithAdmission releases the selector fence after command admission, before
// waiting for a host. This gives profile selection and in-flight bookkeeping
// one order without holding the selector lock across a long poll.
func (b *Bridge) DoWithAdmission(ctx context.Context, conversation, op string, args json.RawMessage, release func()) (json.RawMessage, error) {
	return b.runWithAdmission(ctx, nil, conversation, op, args, false, false, release, uploadSource{})
}

// DoOwnedWithAdmission is DoWithAdmission for an owner that may act only on
// tabs it opened or was given, in this profile: no foreign or unowned tab, no full
// tab listing, and a cancelled caller's queued command is never handed out.
func (b *Bridge) DoOwnedWithAdmission(ctx context.Context, owner, op string, args json.RawMessage, release func()) (json.RawMessage, error) {
	return b.doOwnedWithAdmission(ctx, owner, op, args, nil, release)
}

func (b *Bridge) doOwnedWithAdmission(ctx context.Context, owner, op string, args json.RawMessage, lifetime context.Context, release func()) (json.RawMessage, error) {
	return b.runWithAdmission(ctx, lifetime, owner, op, args, true, false, release, uploadSource{})
}

func (b *Bridge) runWithAdmission(ctx, lifetime context.Context, owner, op string, args json.RawMessage, strict, explicit bool, release func(), files uploadSource) (json.RawMessage, error) {
	var once sync.Once
	unlock := func() { once.Do(release) }
	defer unlock()
	return b.run(ctx, owner, op, args, unlock, false, strict, explicit, lifetime, files)
}

// PersonOpenWithAdmission opens a new tab for a Session at the person's own
// request. The tab belongs to the Session like one its agent opened, but it
// starts taken over by the person, so the agent's commands to it wait until
// the person hands it back. The stop, the machine switch and the audit apply
// exactly as to an agent's open; the row is marked as the person's.
func (b *Bridge) PersonOpenWithAdmission(ctx context.Context, conversation, address, layout string, release func()) (json.RawMessage, error) {
	var once sync.Once
	unlock := func() { once.Do(release) }
	defer unlock()
	open := map[string]string{"url": address}
	// A phone layout is set before the first request (extension 0.3.0; an
	// older one ignores it and the viewer switches the layout afterwards).
	if layout == "mobile" {
		open["viewport"] = "mobile"
	}
	args, err := json.Marshal(open)
	if err != nil {
		return nil, BadRequest
	}
	return b.do(ctx, conversation, "open", args, unlock, true)
}

func (b *Bridge) do(ctx context.Context, conversation, op string, args json.RawMessage, admitted func(), person bool) (json.RawMessage, error) {
	return b.run(ctx, conversation, op, args, admitted, person, false, person, nil, uploadSource{})
}

func (b *Bridge) checkCommandLifetimeLocked(ctx, lifetime context.Context, op string, strict, editing bool) error {
	if editing && b.host.Editing != "1" || op == "upload" && b.host.UploadPaths != "1" {
		return ExtensionReloadRequired
	}
	if (strict || op == "upload") && ctx.Err() != nil {
		return Cancelled
	}
	if lifetime != nil && lifetime.Err() != nil {
		return Cancelled
	}
	if lifetime != nil && op == "open" && b.host.ScopedTabs != "1" {
		return ExtensionReloadRequired
	}
	return nil
}

func (b *Bridge) prepareCommandLocked(conversation, op string, tab int, args json.RawMessage, person bool, lifetime context.Context) (Command, error) {
	c := Command{ID: newID(), Op: op, Tab: tab, Args: args, GroupAnchor: b.sharedTabs[tab], Person: person, conversation: conversation, lifetime: lifetime}
	if lifetime != nil && op == "open" {
		c.Op, c.Tab = scopedOpenOp, 0
	}
	if op == "close" {
		if id := b.scopedOpenID(conversation, tab); id != "" {
			c.Op, c.Scope = scopedCloseOp, id
		}
		b.closing[tab] = c.ID
		if b.saveTabs() != nil {
			delete(b.closing, tab)
			return Command{}, StateWriteFailed
		}
	}
	return c, nil
}

func (b *Bridge) agentCommandTabLocked(conversation, op string, tab int, strict bool) (int, error) {
	if b.disabled {
		return tab, Disabled
	}
	if b.stateErr != nil {
		return tab, StateWriteFailed
	}
	if b.stopped {
		return tab, Stopped
	}
	if !b.hostConnected() {
		return tab, HostMissing
	}
	if tab == 0 && op != "open" && op != "tabs" {
		tab = b.current[conversation]
		if tab == 0 {
			return tab, NoTab
		}
	}
	if tab != 0 {
		if b.closing[tab] != "" {
			return tab, Closing
		}

		if (op == "close" || op == "navigate" || op == "upload" || b.mode == "user_chrome") && b.owner[tab] != conversation {
			return tab, OtherSessionsTab
		}
		if owner := b.owner[tab]; owner != "" && owner != conversation {
			return tab, OtherSessionsTab
		}
		if strict && op != "open" && b.owner[tab] != conversation {
			return tab, OtherSessionsTab
		}
		if b.person[tab] {
			return tab, PersonControlling
		}
		if b.sharedTabs[tab] != 0 {
			switch op {
			case "close":
				return tab, SharedTabClose
			case "navigate":
				return tab, OtherSessionsTab
			}
		}
	}
	return tab, nil
}

func (b *Bridge) checkAgentResultLocked(op string, c Command, scope commandTabState, res Result) Result {
	tab := c.Tab
	// A late answer cannot cross a stop or control handoff, even if control
	// was handed back before the extension answered. Discard frames and text.
	settledClose := op == "close" && res.OK && res.Tab == tab
	settledRelease := op == "release" && c.GroupAnchor != 0 && res.OK && res.Tab == tab && b.owner[tab] == ""
	if b.disabled || b.permissionEpoch != scope.permissionEpoch {
		res = Result{ID: c.ID, Tab: tab, Error: string(Disabled)}
	} else if b.stopped || b.stopEpoch != scope.stopEpoch {
		res = Result{ID: c.ID, Tab: tab, Error: string(Stopped)}
	} else if tab != 0 && scope.owner != "" && b.owner[tab] != scope.owner && !settledClose && !settledRelease {
		res = Result{ID: c.ID, Tab: tab, Error: string(NoTab)}
	} else if tab != 0 && (b.person[tab] || b.controlEpoch[tab] != scope.controlEpoch) && !settledClose && !settledRelease {
		res = Result{ID: c.ID, Tab: tab, Error: string(PersonControlling)}
	}
	if res.OK && c.lifetime != nil && c.lifetime.Err() != nil {
		res = Result{ID: c.ID, Tab: tab, Error: string(TimedOut)}
	}
	return res
}

func (b *Bridge) applyAgentTabResultLocked(conversation, op string, c Command, res Result, person, explicit bool, currentAtStart int) Result {
	if res.OK && res.Tab != 0 && c.Op != scopedOpenOp && c.Op != scopedCloseOp {
		if op == "open" {
			delete(b.opens.unclaimed, res.Tab)
			b.owner[res.Tab] = conversation
			if explicit {
				b.explicitTabs[res.Tab] = true
			}
			if person {
				b.person[res.Tab] = true
				b.controlEpoch[res.Tab]++
			}
		}
		if op == "release" && c.GroupAnchor != 0 {
			b.forgetLocked(res.Tab)
		} else if op == "release" || op == "close" {
			delete(b.owner, res.Tab)
			delete(b.explicitTabs, res.Tab)
			if op == "close" {
				delete(b.uploadSent, res.Tab)
				delete(b.person, res.Tab)
				delete(b.controlEpoch, res.Tab)
			}
			if b.current[conversation] == res.Tab {
				delete(b.current, conversation)
				if op == "close" {
					for other, owner := range b.owner {
						if owner == conversation && other > b.current[conversation] {
							b.current[conversation] = other
						}
					}
				}
			}
		} else if op != "tabs" && !b.followedPopup(conversation, c, currentAtStart) {
			b.current[conversation] = res.Tab
		}
		if b.saveTabs() != nil {
			res = Result{ID: c.ID, Tab: res.Tab, Error: string(StateWriteFailed)}
		}
	}
	return res
}

func (b *Bridge) releaseAgentWaitLocked(c Command) bool {
	delete(b.waiting, c.ID)
	delete(b.inflight, c.ID)
	unsent := b.withheld[c.ID]
	delete(b.withheld, c.ID)
	for _, queued := range b.queue {
		if queued.ID == c.ID {
			unsent = true
			break
		}
	}
	return unsent
}
