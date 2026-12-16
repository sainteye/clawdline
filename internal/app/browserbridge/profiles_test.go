package browserbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/browserpolicy"
)

func profilesPolicy() browserpolicy.Policy {
	return browserpolicy.Policy{Order: []string{"native", "isolated", "user_chrome"}, Automatic: map[string]bool{"native": true, "isolated": false, "user_chrome": false}}
}

func profilesHost(t *testing.T, h *Profiles, mode string, handle func(Command) Result) *Bridge {
	t.Helper()
	return profilesHostWithInfo(t, h, HostInfo{Mode: mode, Version: "fixture", ManagedTabs: "1"}, handle)
}

func profilesHostWithInfo(t *testing.T, h *Profiles, info HostInfo, handle func(Command) Result) *Bridge {
	t.Helper()
	mode := info.Mode
	b, err := h.Channel(mode)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	probe, doneProbe := context.WithCancel(ctx)
	doneProbe()
	b.Poll(probe, info)
	done := make(chan struct{})
	next := 9
	go func() {
		defer close(done)
		for {
			commands := b.Poll(ctx, info)
			if ctx.Err() != nil {
				return
			}
			for _, command := range commands {
				var result Result
				if handle != nil {
					result = handle(command)
				} else {
					tab := command.Tab
					if command.Op == "open" {
						tab = next
						next++
					}
					value, _ := json.Marshal(map[string]any{"profile": mode, "tab": tab})
					result = Result{ID: command.ID, Tab: tab, OK: true, Value: value}
				}
				if err := h.Deliver(mode, []Result{result}); err != nil {
					return
				}
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("profile fixture host did not stop")
		}
	})
	return b
}

func TestExplicitSessionBrowserDoesNotChangeAutomaticPolicy(t *testing.T) {
	h, err := OpenProfiles("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	profilesHost(t, h, "isolated", nil)
	policy := profilesPolicy()
	before, _ := json.Marshal(policy)
	if _, err := h.DoSession(context.Background(), "one", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "isolated", true); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(policy)
	if string(before) != string(after) {
		t.Fatal("explicit choice changed global policy")
	}
	if _, err := h.DoSession(context.Background(), "two", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "", false); err != NativeTools {
		t.Fatalf("another Session inherited the override: %v", err)
	}
	if _, err := h.DoSession(context.Background(), "one", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "user_chrome", true); err != SetupRequired {
		t.Fatalf("unconfigured Chrome was usable: %v", err)
	}
	mode, _, _ := h.SelectedStatus("one", policy)
	if mode != "isolated" {
		t.Fatal("failed setup changed selected browser")
	}
}

func TestChromeProfilesHaveIndependentTabNumbersAndPersonControl(t *testing.T) {
	h, err := OpenProfiles("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := profilesHost(t, h, "isolated", nil)
	profilesHost(t, h, "user_chrome", nil)
	policy := profilesPolicy()
	for _, row := range []struct{ session, mode string }{{"one", "isolated"}, {"two", "user_chrome"}} {
		if _, err := h.DoSession(context.Background(), row.session, "open", json.RawMessage(`{"url":"https://example.com"}`), policy, row.mode, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.SetPersonControlForMode(9, true, "isolated"); err != nil {
		t.Fatal(err)
	}
	value, err := h.DoSession(context.Background(), "two", "read", nil, policy, "", false)
	if err != nil || !json.Valid(value) {
		t.Fatalf("other profile was disturbed: %s %v", value, err)
	}
	if _, err := h.DoSession(context.Background(), "one", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "user_chrome", true); err != PersonControlling {
		t.Fatalf("moved a person's active page: %v", err)
	}
	if err := a.SetPersonControlForMode(9, false, "isolated"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.DoSession(context.Background(), "one", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "user_chrome", true); err != nil {
		t.Fatal(err)
	}
	if _, err := h.TabChannel("isolated", 9); err != WrongMode {
		t.Fatalf("old phone frame still controls previous profile: %v", err)
	}
	mode, status, _ := h.SelectedStatus("two", policy)
	if mode != "user_chrome" || len(status.Tabs) != 1 || status.Tabs[0].Tab != 9 || status.Tabs[0].Mode != "user_chrome" {
		t.Fatalf("other Session tab changed: %s %+v", mode, status)
	}
}

func TestSessionBrowserSelectionCannotCrossAnAdmittedCommand(t *testing.T) {
	h, err := OpenProfiles("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	received, finish := make(chan struct{}), make(chan struct{})
	profilesHost(t, h, "isolated", func(c Command) Result {
		close(received)
		<-finish
		return Result{ID: c.ID, Tab: 9, OK: true, Value: json.RawMessage(`{"tab":9}`)}
	})
	profilesHost(t, h, "user_chrome", nil)
	policy := profilesPolicy()
	done := make(chan error, 1)
	go func() {
		_, err := h.DoSession(context.Background(), "one", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "isolated", true)
		done <- err
	}()
	<-received
	_, err = h.DoSession(context.Background(), "one", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "user_chrome", true)
	close(finish)
	if err != SessionBusy {
		t.Fatalf("switched while the first operation was admitted: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestProfileSelectionsAndStopSurviveRestartWithoutRewritingUnknownState(t *testing.T) {
	dir := t.TempDir()
	h, err := OpenProfiles(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	profilesHost(t, h, "isolated", nil)
	policy := profilesPolicy()
	if _, err := h.DoSession(context.Background(), "one", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "isolated", true); err != nil {
		t.Fatal(err)
	}
	if err := h.SetStopped(true); err != nil {
		t.Fatal(err)
	}
	restored, err := OpenProfiles(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	mode, status, _ := restored.SelectedStatus("one", policy)
	if mode != "isolated" || !status.Stopped || len(status.Tabs) != 1 {
		t.Fatalf("restart lost state: %s %+v", mode, status)
	}
	if _, err := restored.DoSession(context.Background(), "one", "read", nil, policy, "isolated", true); err != Stopped {
		t.Fatalf("explicit choice resumed emergency stop: %v", err)
	}
	path := filepath.Join(dir, "browser-profiles.json")
	corrupt := []byte(`{"primary":"unexpected","selected":{},"stopped":false}`)
	if err := os.WriteFile(path, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenProfiles(dir, nil, nil); err == nil {
		t.Fatal("invalid stored router state accepted")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(corrupt) {
		t.Fatal("unknown state was overwritten at startup")
	}
}

func TestUnknownLegacyResultsAreNotAcknowledgedInAnotherProfile(t *testing.T) {
	h, err := OpenProfiles("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Deliver("", []Result{{ID: "unknown-close", Tab: 9, OK: true, Value: json.RawMessage(`{"closed":true}`)}}); !errors.Is(err, WrongMode) {
		t.Fatalf("unknown legacy close acknowledged: %v", err)
	}
}

func TestAnAdmittedPhoneReadPreventsChangingItsSessionBrowser(t *testing.T) {
	h, err := OpenProfiles("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	received, finish := make(chan struct{}), make(chan struct{})
	profilesHost(t, h, "isolated", func(c Command) Result {
		if c.Op == "screenshot" {
			close(received)
			<-finish
		}
		return Result{ID: c.ID, Tab: 9, OK: true, Value: json.RawMessage(`{"tab":9}`)}
	})
	profilesHost(t, h, "user_chrome", nil)
	policy := profilesPolicy()
	if _, err := h.DoSession(context.Background(), "one", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "isolated", true); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := h.PersonDo(context.Background(), "isolated", "screenshot", 9, nil); done <- err }()
	<-received
	_, err = h.DoSession(context.Background(), "one", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "user_chrome", true)
	close(finish)
	if err != SessionBusy {
		t.Fatalf("phone operation crossed browser selection: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestManyHistoricalBrowserChoicesDoNotBlockChromeOpen(t *testing.T) {
	h, err := OpenProfiles("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	policy := profilesPolicy()
	for n := 0; n < 256; n++ {
		if _, err := h.DoSession(t.Context(), fmt.Sprint("historical-", n), "read", nil, policy, "native", true); err != NativeTools {
			t.Fatalf("choice %d: %v", n, err)
		}
	}
	profilesHost(t, h, "isolated", nil)
	if _, err := h.DoSession(t.Context(), "new-session", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "isolated", true); err != nil {
		t.Fatalf("historical choices blocked a new tab: %v", err)
	}
}

func TestLegacyBrowserChoicesDoNotSurviveUpgrade(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "browser-profiles.json")
	raw := []byte(`{"version":1,"primary":"isolated","stopped":false,"selected":{"historical":{"mode":"user_chrome","explicit":true}}}`)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	h, err := OpenProfiles(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	mode, _, _ := h.SelectedStatus("historical", profilesPolicy())
	if mode != "native" {
		t.Fatalf("legacy history selected %s", mode)
	}
}

func TestProfileStateReadHonorsItsByteBoundAndPreservesFutureFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "browser-profiles.json")
	raw := []byte(`{"version":1,"primary":"isolated","selected":{},"stopped":false}`)
	exact := append(append([]byte{}, raw...), bytes.Repeat([]byte(" "), MaxProfileStateBytes-len(raw))...)
	if err := os.WriteFile(path, exact, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenProfiles(dir, nil, nil); err != nil {
		t.Fatalf("exact byte bound: %v", err)
	}
	oversized := append(exact, ' ')
	if err := os.WriteFile(path, oversized, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenProfiles(dir, nil, nil); err == nil {
		t.Fatal("oversized selector state accepted")
	}
	future := []byte(`{"version":1,"primary":"isolated","selected":{},"stopped":false,"future_grant":true}`)
	if err := os.WriteFile(path, future, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenProfiles(dir, nil, nil); err == nil {
		t.Fatal("unknown future authority field accepted")
	}
	data, _ := os.ReadFile(path)
	if !bytes.Equal(data, future) {
		t.Fatal("future state was rewritten")
	}
}

func TestAPersonsActiveTabIsNotReplacedByAnotherOpenInTheSameSession(t *testing.T) {
	h, err := OpenProfiles("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	profilesHost(t, h, "isolated", nil)
	policy := profilesPolicy()
	if _, err := h.DoSession(context.Background(), "one", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "isolated", true); err != nil {
		t.Fatal(err)
	}
	if err := h.SetPersonControl("isolated", 9, true); err != nil {
		t.Fatal(err)
	}
	if _, err := h.DoSession(context.Background(), "one", "open", json.RawMessage(`{"url":"https://example.com/other"}`), policy, "isolated", true); err != PersonControlling {
		t.Fatalf("new open replaced the person's current page: %v", err)
	}
}

func TestAutomaticSelectionSkipsOnlyBeforeTheSessionStarts(t *testing.T) {
	h, err := OpenProfiles("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	profilesHost(t, h, "isolated", nil)
	policy := profilesPolicy()
	policy.Order = []string{"user_chrome", "isolated", "native"}
	policy.Automatic["user_chrome"], policy.Automatic["isolated"] = true, true
	raw, err := h.DoSession(t.Context(), "one", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "", false)
	if err != nil || !bytes.Contains(raw, []byte(`"profile":"isolated"`)) {
		t.Fatalf("unavailable first browser was not skipped: %s %v", raw, err)
	}
	profilesHost(t, h, "user_chrome", nil)
	mode, _, _ := h.SelectedStatus("one", policy)
	if mode != "isolated" {
		t.Fatal("later availability switched a started Session")
	}
	mode, _, _ = h.SelectedStatus("two", policy)
	if mode != "user_chrome" {
		t.Fatal("new Session did not follow the priority")
	}
}

func TestFailedProfileStopCanBeSavedAgainWithoutResuming(t *testing.T) {
	dir := t.TempDir()
	h, err := OpenProfiles(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	original := h.path
	h.path = filepath.Join(dir, "missing", "state.json")
	if err := h.SetStopped(true); err != StateWriteFailed {
		t.Fatalf("failed stop was acknowledged: %v", err)
	}
	if err := h.SetStopped(false); err != StateWriteFailed {
		t.Fatalf("unsaved stop resumed: %v", err)
	}
	h.path = original
	if err := h.SetStopped(true); err != nil {
		t.Fatalf("retry after storage recovery: %v", err)
	}
	policy := profilesPolicy()
	if _, err := h.DoSession(t.Context(), "one", "open", nil, policy, "isolated", true); err != Stopped {
		t.Fatalf("retry resumed: %v", err)
	}
	if err := h.SetStopped(false); err != nil {
		t.Fatal(err)
	}
	restarted, err := OpenProfiles(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, status, _ := restarted.SelectedStatus("one", policy)
	if status.Stopped {
		t.Fatal("durable resume was lost")
	}
}

func TestMachineTabLimitSpansChromeProfilesAndRecoversAfterClose(t *testing.T) {
	h, err := OpenProfiles("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	profilesHost(t, h, "isolated", nil)
	profilesHost(t, h, "user_chrome", nil)
	h.SetOpenTabLimit(1)
	policy := profilesPolicy()
	args := json.RawMessage(`{"url":"https://example.com"}`)
	if _, err := h.DoSession(t.Context(), "first", "open", args, policy, "isolated", true); err != nil {
		t.Fatal(err)
	}
	_, status, _ := h.SelectedStatus("second", policy)
	if status.OpenTabs != 1 || status.OpenTabLimit != 1 || status.OpenTabAvailable {
		t.Fatalf("wrong status at the machine limit: %+v", status)
	}
	_, err = h.DoSession(t.Context(), "second", "open", args, policy, "user_chrome", true)
	var full *OpenTabsFull
	if !errors.As(err, &full) || len(full.Owners) != 1 || full.Owners[0] != "first (1)" {
		t.Fatalf("open at limit: %v", err)
	}
	if _, err := h.DoSession(t.Context(), "first", "close", nil, policy, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.DoSession(t.Context(), "second", "open", args, policy, "user_chrome", true); err != nil {
		t.Fatalf("closing a tab did not restore capacity: %v", err)
	}
}

func TestLostOpenReceiptIsReconciledAfterRestart(t *testing.T) {
	for _, live := range []bool{false, true} {
		t.Run(fmt.Sprint("open=", live), func(t *testing.T) {
			dir := t.TempDir()
			h, err := OpenProfiles(dir, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			h.SetOpenTabLimit(1)
			b, _ := h.Channel("isolated")
			info := HostInfo{Mode: "isolated", Version: "fixture", ManagedTabs: "1", TabGroups: "1", OpenInventory: "1"}
			probe, stop := context.WithCancel(t.Context())
			stop()
			b.Poll(probe, info)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			policy := profilesPolicy()
			args := json.RawMessage(`{"url":"https://example.com"}`)
			go func() {
				_, err := h.DoSession(ctx, "first", "open", args, policy, "isolated", true)
				done <- err
			}()
			waitQueued(t, b, 1)
			commands := b.Poll(probe, info)
			if len(commands) != 1 {
				t.Fatalf("expected an admitted open, got %+v", commands)
			}
			cancel()
			if err := <-done; err != TimedOut {
				t.Fatalf("lost open = %v", err)
			}

			restarted, err := OpenProfiles(dir, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			restarted.SetOpenTabLimit(1)
			var actual atomic.Int64
			if live {
				actual.Store(42)
			}
			profilesHostWithInfo(t, restarted, info, func(c Command) Result {
				tab := int(actual.Load())
				var tabs []map[string]int
				if tab != 0 {
					tabs = []map[string]int{{"tab": tab}}
				} else {
					tabs = []map[string]int{}
				}
				value, _ := json.Marshal(map[string]any{"tabs": tabs, "opens": map[string]int{commands[0].ID: tab}})
				return Result{ID: c.ID, OK: true, Value: value}
			})
			profilesHost(t, restarted, "user_chrome", nil)
			_, err = restarted.DoSession(t.Context(), "second", "open", args, policy, "user_chrome", true)
			if live {
				var full *OpenTabsFull
				if !errors.As(err, &full) || full.Open != 1 || full.Pending != 0 {
					t.Fatalf("live lost open must still occupy capacity: %v", err)
				}
				_, status, _ := restarted.SelectedStatus("first", policy)
				if len(status.Tabs) != 0 {
					t.Fatalf("an unconfirmed tab acquired owner access: %+v", status)
				}
				actual.Store(0)
				_, err = restarted.DoSession(t.Context(), "second", "open", args, policy, "user_chrome", true)
			}
			if err != nil {
				t.Fatalf("absent tab still consumes capacity: %v", err)
			}
		})
	}
}

func TestUpgradePreservesExplicitGrantForExistingTab(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"browser-profiles.json": `{"version":1,"primary":"isolated","stopped":false,"selected":{"existing":{"mode":"isolated","explicit":true}}}`,
		TabsFile:                `{"mode":"isolated","owner":{"42":"existing"},"current":{"existing":42},"person":[],"muted":[]}`,
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h, err := OpenProfiles(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "browser-profiles.json"))
	if err != nil || bytes.Contains(raw, []byte("selected")) {
		t.Fatalf("legacy selector history remains: %s, %v", raw, err)
	}
	profilesHost(t, h, "isolated", nil)
	if _, err := h.DoSession(t.Context(), "existing", "close", nil, profilesPolicy(), "", false); err != nil {
		t.Fatalf("existing explicitly granted tab cannot be closed: %v", err)
	}
}

func TestDefiniteScopedOpenFailureReleasesMachineCapacity(t *testing.T) {
	h, err := OpenProfiles("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.SetOpenTabLimit(1)
	b, _ := h.Channel("isolated")
	lifetime, end := context.WithCancel(t.Context())
	defer end()
	caller, open := startScopedOpen(t, b, t.Context(), lifetime)
	if err := b.Deliver([]Result{{ID: open.ID, Error: "creation refused", OpenMissing: true}}); err != nil {
		t.Fatal(err)
	}
	if err := <-caller; err == nil {
		t.Fatal("expected open failure")
	}
	_, status, _ := h.SelectedStatus("next", profilesPolicy())
	if !status.OpenTabAvailable {
		t.Fatalf("failed open still consumes capacity: %+v", status)
	}
}
