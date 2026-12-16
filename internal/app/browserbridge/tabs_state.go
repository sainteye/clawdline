package browserbridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// TabsFile keeps which Session owns which tab, the person's takeovers and
// the muted Sessions across a daemon restart. Without it a restart (an
// update, another Session's dev install) left every agent tab ownerless and
// the panel saying the Session had none (seen on 2026-11-12).
const TabsFile = "browser-tabs.json"

type tabsState struct {
	SentOpens map[string]string    `json:"sent_opens,omitempty"`
	Unclaimed map[int]string       `json:"unclaimed,omitempty"`
	Explicit  map[int]bool         `json:"explicit,omitempty"`
	Mode      string               `json:"mode,omitempty"`
	Closing   map[int]string       `json:"closing,omitempty"`
	Uploading map[int]string       `json:"uploading,omitempty"`
	Shared    map[int]int          `json:"shared,omitempty"`
	Scoped    map[string]scopedTab `json:"scoped,omitempty"`
	Stopped   bool                 `json:"stopped"`
	Owner     map[string]string    `json:"owner"`
	Current   map[string]int       `json:"current"`
	Person    []int                `json:"person"`
	Muted     []string             `json:"muted"`
}

// saveTabs writes the control state atomically; the caller holds b.mu.
// A failed write remains visible until a later explicit save succeeds.
func (b *Bridge) saveTabs() (err error) {
	defer func() { b.stateErr = err }()
	if b.tabsPath == "" {
		return nil
	}
	st := tabsState{SentOpens: b.opens.sent, Unclaimed: b.opens.unclaimed, Explicit: b.explicitTabs, Mode: b.mode, Closing: b.closing, Uploading: b.uploadSent, Scoped: b.scopedTabs, Shared: b.sharedTabs, Stopped: b.stopped, Owner: map[string]string{}, Current: b.current, Person: []int{}, Muted: []string{}}
	for t, c := range b.owner {
		st.Owner[strconv.Itoa(t)] = c
	}
	for t, on := range b.person {
		if on {
			st.Person = append(st.Person, t)
		}
	}
	for c := range b.muted {
		st.Muted = append(st.Muted, c)
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(b.tabsPath), ".browser-tabs-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Chmod(0o600)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), b.tabsPath)
}

func (b *Bridge) loadTabs(path string) (err error) {
	defer func() {
		if err != nil {
			b.stateErr = err
			b.stopped = true
		}
	}()
	b.tabsPath = path
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var st tabsState
	if err := json.Unmarshal(data, &st); err != nil {
		return err
	}
	if len(st.Scoped) > MaxScopedTabs {
		return StateWriteFailed
	}
	for id, tab := range st.Scoped {
		if id == "" || tab.Owner == "" || tab.Tab < 0 {
			return StateWriteFailed
		}
		b.scopedTabs[id] = tab
	}
	for id, owner := range st.SentOpens {
		if id == "" || owner == "" {
			return StateWriteFailed
		}
		b.opens.sent[id], b.opens.pending[id] = owner, owner
	}
	b.stopped = st.Stopped
	if st.Mode == "user_chrome" {
		b.mode = st.Mode
	}
	for tab, id := range st.Closing {
		if tab > 0 && id != "" {
			b.closing[tab] = id
		}
	}
	for k, c := range st.Owner {
		if t, err := strconv.Atoi(k); err == nil && t > 0 && c != "" {
			b.owner[t] = c
		}
	}
	for tab, owner := range st.Unclaimed {
		if tab > 0 && owner != "" && b.owner[tab] == "" {
			b.opens.unclaimed[tab] = owner
		}
	}
	for tab, explicit := range st.Explicit {
		if explicit && b.owner[tab] != "" {
			b.explicitTabs[tab] = true
		}
	}
	for tab, anchor := range st.Shared {
		if tab <= 0 || anchor <= 0 || anchor == tab || b.owner[tab] == "" {
			return StateWriteFailed
		}
		b.sharedTabs[tab] = anchor
	}
	for tab, id := range st.Uploading {
		if tab <= 0 || !validUploadDirectory(id) {
			return StateWriteFailed
		}
		b.uploadSent[tab] = id
	}

	for c, t := range st.Current {
		if b.owner[t] == c {
			b.current[c] = t
		}
	}
	for _, t := range st.Person {
		b.person[t] = true
	}
	for _, c := range st.Muted {
		b.muted[c] = true
	}
	return nil
}

// Forget drops a tab the extension reports closed, so it stops being listed
// as a Session's tab.
func (b *Bridge) Forget(tab int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.forgetLocked(tab)
	b.saveTabs()
}

func (b *Bridge) forgetLocked(tab int) {
	b.cancelUploadPreparations(tab)
	delete(b.uploadSent, tab)
	delete(b.closing, tab)
	c, anchor := b.owner[tab], b.sharedTabs[tab]
	delete(b.owner, tab)
	delete(b.explicitTabs, tab)
	delete(b.opens.unclaimed, tab)
	delete(b.sharedTabs, tab)
	delete(b.person, tab)
	delete(b.controlEpoch, tab)
	if c != "" && b.current[c] == tab {
		delete(b.current, c)
		if anchor != 0 && b.owner[anchor] == c {
			b.current[c] = anchor
		}
	}
}

// Quiet reports whether nothing on this channel needs Chrome to stay up: no
// command queued or in flight, no tab the person has taken over, no close
// waiting for its receipt, and no recorded action within the last quiet
// period. The test Chrome is relaunched to load a new extension only then.
func (b *Bridge) Quiet(now time.Time, quiet time.Duration) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.queue) > 0 || len(b.inflight) > 0 || len(b.uploadSent) > 0 {
		return false
	}
	for _, on := range b.person {
		if on {
			return false
		}
	}
	for _, id := range b.closing {
		if id != "" {
			return false
		}
	}
	if n := len(b.audit); n > 0 && now.Sub(time.Unix(b.audit[n-1].At, 0)) < quiet {
		return false
	}
	return true
}

// ForgetAll drops every tab this channel remembers, after its browser was
// restarted and those tabs are gone.
func (b *Bridge) ForgetAll() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.forgetAllLocked()
	b.saveTabs()
}

// ForgetInactiveTabs drops remembered tabs and receipts after the caller
// proves the Chrome profile is no longer running. A host that reconnected
// before this lock was taken keeps its state.
func (b *Bridge) ForgetInactiveTabs() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.hostConnected() || len(b.inflight) != 0 || len(b.queue) != 0 {
		return nil
	}
	if b.stateErr != nil {
		return b.stateErr
	}
	if len(b.owner)+len(b.person)+len(b.opens.unclaimed)+len(b.opens.sent)+len(b.scopedTabs)+len(b.closing) == 0 {
		return nil
	}
	b.forgetAllLocked()
	clear(b.opens.pending)
	clear(b.opens.sent)
	clear(b.scopedTabs)
	clear(b.closing)
	return b.saveTabs()
}

func (b *Bridge) forgetAllLocked() {
	for tab := range b.owner {
		b.forgetLocked(tab)
	}
	for tab := range b.person {
		b.forgetLocked(tab)
	}
	clear(b.opens.unclaimed)
}

// ForgetClosedTabs asks Chrome which tracked tab IDs still exist and forgets
// the ones that are gone, takeovers included. A
// Chrome that was restarted leaves its old tabs in the saved state; without
// this, a takeover of a tab that no longer exists kept the test Chrome from
// ever counting as quiet (2026-11-15). A refused or unanswered listing
// forgets nothing.
func (b *Bridge) ForgetClosedTabs(ctx context.Context) error {
	b.mu.Lock()
	if !b.hostConnected() {
		b.mu.Unlock()
		return HostMissing
	}
	if len(b.queue) >= MaxPendingCommands {
		b.mu.Unlock()
		return QueueFull
	}
	checked := map[int]string{}
	anchors := map[int]int{}
	for tab, owner := range b.owner {
		checked[tab], anchors[tab] = owner, b.sharedTabs[tab]
	}
	for tab := range b.person {
		checked[tab], anchors[tab] = b.owner[tab], b.sharedTabs[tab]
	}
	for tab := range b.opens.unclaimed {
		checked[tab], anchors[tab] = "", 0
	}
	opens := map[string]bool{}
	if b.host.OpenInventory == "1" {
		for id := range b.opens.sent {
			if b.waiting[id] == nil {
				opens[id] = false
			}
		}
		for id, attempt := range b.scopedTabs {
			if attempt.Tab == 0 && b.waiting[id] == nil {
				opens[id] = true
			}
		}
	}
	if len(checked) == 0 && len(opens) == 0 {
		b.mu.Unlock()
		return nil
	}
	c := Command{ID: newID(), Op: "tabs"}
	if b.host.TabGroups == "1" {
		c.Op = "owned_tabs"
		c.Args, _ = json.Marshal(anchors)
	}
	if len(opens) != 0 {
		c.Op = "inspect_tabs"
		c.Args, _ = json.Marshal(map[string]any{"tabs": anchors, "opens": opens})
	}
	ch := make(chan Result, 1)
	b.waiting[c.ID] = ch
	b.queue = append(b.queue, c)
	b.signal()
	b.mu.Unlock()
	timer := time.NewTimer(b.timeout)
	defer timer.Stop()
	var res Result
	select {
	case res = <-ch:
	case <-timer.C:
		res = Result{Error: string(TimedOut)}
	case <-ctx.Done():
		res = Result{Error: string(TimedOut)}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.waiting, c.ID)
	b.dropQueued(c.ID)
	if !res.OK {
		return Refusal(res.Error)
	}
	var listed struct {
		Opens map[string]int `json:"opens"`
		Tabs  []struct {
			Tab int `json:"tab"`
		} `json:"tabs"`
	}
	if json.Unmarshal(res.Value, &listed) != nil || listed.Tabs == nil {
		return BadRequest
	}
	live := map[int]bool{}
	for _, t := range listed.Tabs {
		live[t.Tab] = true
	}
	changed := false
	for tab, owner := range checked {
		if !live[tab] && b.owner[tab] == owner && b.closing[tab] == "" {
			b.forgetLocked(tab)
			changed = true
		}
	}
	if b.reconcileOpenAttemptsLocked(opens, listed.Opens) {
		changed = true
	}
	if changed {
		return b.saveTabs()
	}
	return nil
}

// Only a tab already bound to the same owner and profile inherits a legacy grant.
func (b *Bridge) migrateTabGrants(choices map[string]SessionBrowser) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	changed := false
	for tab, owner := range b.owner {
		if choice := choices[owner]; choice.Explicit && choice.Mode == b.mode && !b.explicitTabs[tab] {
			b.explicitTabs[tab] = true
			changed = true
		}
	}
	if changed {
		return b.saveTabs()
	}
	return nil
}
