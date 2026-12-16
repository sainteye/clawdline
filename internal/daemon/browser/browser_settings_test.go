package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/browserbridge"
)

func TestBrowserSettingsAreTwoSwitchesOffByDefault(t *testing.T) {
	s := newTestBrowser(t)
	f := newBrowserFixture(t, s)
	send := func(token, method, body string) (int, map[string]any) {
		t.Helper()
		answer := (call{method: method, path: "/v1/browser/settings", body: body,
			headers: map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json", actorHeader: actorDevice}}).do(f.h)
		var got map[string]any
		_ = json.Unmarshal(answer.Body.Bytes(), &got)
		return answer.Code, got
	}
	code, got := send(f.send, "GET", "")
	if code != 200 || got["browser_enabled"] != false || got["browser_notify_new_site"] != false || len(got) != 5 || got["browser_mode"] != "native" {
		t.Fatalf("a new machine: %d %v", code, got)
	}
	probe, cancelProbe := context.WithCancel(t.Context())
	cancelProbe()
	s.Profiles().Legacy().Poll(probe, browserbridge.HostInfo{Mode: "isolated", Version: "fixture"})
	code, got = send(f.send, "POST", `{"browser_enabled":true}`)
	if code != 200 || got["browser_enabled"] != true || got["browser_notify_new_site"] != false {
		t.Fatalf("turning browser use on: %d %v", code, got)
	}
	if !s.browserSetting("browser_enabled") {
		t.Fatal("the bridge does not see the switch the route wrote")
	}
	code, got = send(f.send, "POST", `{"browser_notify_new_site":true}`)
	if code != 200 || got["browser_enabled"] != true || got["browser_notify_new_site"] != true {
		t.Fatalf("a partial write changed the other switch: %d %v", code, got)
	}
	for _, body := range []string{`{"codegraph_enabled":true}`, `{"browser_enabled":"yes"}`, `{"browser_enabled":1}`, `[]`, `{"browser_enabled":true}{}`} {
		if code, _ := send(f.send, "POST", body); code != 400 {
			t.Fatalf("%s: %d, want 400", body, code)
		}
	}
	if code, _ := send(f.read, "POST", `{"browser_enabled":false}`); code != 403 {
		t.Fatalf("a device that may only read changed a switch: %d", code)
	}
	if code, _ := send(f.read, "GET", ""); code != 200 {
		t.Fatalf("a device that may read could not read: %d", code)
	}
	// An agent may not turn its own browser use on or off.
	answer := (call{method: "POST", path: "/v1/browser/settings", body: `{"browser_enabled":false}`,
		headers: map[string]string{"X-Clawdline-Orchestrator": f.machine, "Content-Type": "application/json"}}).do(f.h)
	if answer.Code != 403 || !s.browserSetting("browser_enabled") {
		t.Fatalf("the machine token wrote the switch: %d %s", answer.Code, answer.Body)
	}
}

func TestBrowserTabLimitSettingsRoundTrip(t *testing.T) {
	s := newTestBrowser(t)
	f := newBrowserFixture(t, s)
	check := func(token, method, body string, code int, want int) {
		t.Helper()
		answer := (call{method: method, path: "/v1/browser/settings", body: body,
			headers: map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json", actorHeader: actorDevice}}).do(f.h)
		if answer.Code != code {
			t.Fatalf("%s %s: %d %s, want %d", method, body, answer.Code, answer.Body, code)
		}
		if code == http.StatusOK {
			var got struct {
				Limit int `json:"browser_open_tab_limit"`
			}
			if err := json.Unmarshal(answer.Body.Bytes(), &got); err != nil || got.Limit != want {
				t.Fatalf("%s: %s, want limit %d", method, answer.Body, want)
			}
		}
	}
	check(f.read, "GET", "", 200, 16)
	check(f.send, "POST", `{"browser_open_tab_limit":6}`, 200, 6)
	check(f.read, "GET", "", 200, 6)
	check(f.read, "POST", `{"browser_open_tab_limit":7}`, 403, 0)
	for _, invalid := range []string{"0", "-1", "1.5", "null", `"6"`} {
		check(f.send, "POST", `{"browser_open_tab_limit":`+invalid+`}`, 400, 0)
	}
	check(f.read, "GET", "", 200, 6)
}

func TestTheBrowserAuditFiltersBySiteAndTime(t *testing.T) {
	s := newTestBrowser(t)
	f := newBrowserFixture(t, s)
	b := s.Profiles().Legacy()
	b.SetEnabled(false)
	for _, u := range []string{"https://github.com/a", "https://example.com/b", "https://github.com/c"} {
		_, _ = b.Do(t.Context(), "c1", "open", json.RawMessage(`{"url":"`+u+`"}`))
	}
	read := func(query url.Values) (int, []browserbridge.AuditRow) {
		t.Helper()
		answer := (call{method: "GET", path: "/v1/browser/audit?" + query.Encode(),
			headers: map[string]string{"Authorization": "Bearer " + f.read, actorHeader: actorDevice}}).do(f.h)
		var got struct {
			Rows []browserbridge.AuditRow `json:"rows"`
		}
		_ = json.Unmarshal(answer.Body.Bytes(), &got)
		return answer.Code, got.Rows
	}
	// Refused attempts remain visible, including the requested site.
	if code, rows := read(url.Values{"limit": {"10"}}); code != 200 || len(rows) != 3 {
		t.Fatalf("refusals without a host: %d %+v", code, rows)
	}
	// Enable the bridge before recording a successful takeover.
	b.SetEnabled(true)
	if err := b.SetPersonControl(7, true); err != nil {
		t.Fatal(err)
	}
	if code, rows := read(url.Values{"since": {"0"}, "limit": {"10"}}); code != 200 || len(rows) != 4 || rows[0].Op != "takeover" {
		t.Fatalf("since=0: %d %+v", code, rows)
	}
	if code, rows := read(url.Values{"since": {"99999999999"}}); code != 200 || len(rows) != 0 {
		t.Fatalf("since the future: %d %+v", code, rows)
	}
	if code, rows := read(url.Values{"site": {"github.com"}}); code != 200 || len(rows) != 2 {
		t.Fatalf("requested site is filterable: %d %+v", code, rows)
	}
	for _, bad := range []url.Values{{"since": {"-1"}}, {"since": {"yesterday"}}} {
		if code, _ := read(bad); code != 400 {
			t.Fatalf("%v: %d, want 400", bad, code)
		}
	}
}

func TestBrowserStopRefusesAnUnsavedControlState(t *testing.T) {
	s := newTestBrowser(t)
	dir := s.cfg.Dir
	f := newBrowserFixture(t, s)
	if err := s.Profiles().Legacy().SetMuted("c1", true); err != nil {
		t.Fatal(err)
	}
	backup := dir + "-moved"
	if err := os.Rename(dir, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("unavailable"), 0600); err != nil {
		t.Fatal(err)
	}
	restored := false
	defer func() {
		if !restored {
			_ = os.Remove(dir)
			_ = os.Rename(backup, dir)
		}
	}()
	send := func() *httptest.ResponseRecorder {
		return (call{method: "POST", path: "/v1/browser/stop", body: `{"stopped":true}`, headers: map[string]string{"Authorization": "Bearer " + f.send, "Content-Type": "application/json", actorHeader: actorDevice}}).do(f.h)
	}
	first := send()
	if first.Code != http.StatusServiceUnavailable || codeOf(t, first) != "browser_state_write_failed" || !s.Profiles().Legacy().Status().Stopped || !s.Profiles().Legacy().Status().StateError {
		t.Fatalf("false durable acknowledgement: %d %s", first.Code, first.Body)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, dir); err != nil {
		t.Fatal(err)
	}
	restored = true
	again := send()
	if again.Code != http.StatusOK || s.Profiles().Legacy().Status().StateError {
		t.Fatalf("retry: %d %s", again.Code, again.Body)
	}
}

func TestAutomaticPolicyChangesKeepAlreadyAdmittedBrowserCommands(t *testing.T) {
	s := newTestBrowser(t)
	f := newBrowserFixture(t, s)
	path := "/v1/browser/settings"
	headers := map[string]string{"Authorization": "Bearer " + f.send, "Content-Type": "application/json", actorHeader: actorDevice}
	set := func(body string) {
		t.Helper()
		result := (call{method: "POST", path: path, body: body, headers: headers}).do(f.h)
		if result.Code != 200 {
			t.Fatalf("setting: %d %s", result.Code, result.Body)
		}
	}
	bridge := s.Profiles().Legacy()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	bridge.Poll(canceled, browserbridge.HostInfo{Version: "test", ManagedTabs: "1"})
	done := make(chan error, 1)
	go func() { _, err := bridge.Do(t.Context(), "c1", "tabs", nil); done <- err }()
	deadline := time.Now().Add(time.Second)
	for bridge.Status().Pending == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if bridge.Status().Pending != 1 {
		t.Fatal("command did not queue")
	}
	set(`{"browser_policy":{"order":["native","isolated","user_chrome"],"automatic":{"native":true,"isolated":false,"user_chrome":false}}}`)
	if bridge.Status().Pending != 1 {
		t.Fatal("automatic preference withdrew an admitted operation")
	}
	commands := bridge.Poll(t.Context(), browserbridge.HostInfo{Mode: "isolated", Version: "test", ManagedTabs: "1"})
	if len(commands) != 1 {
		t.Fatalf("lost queued operation: %+v", commands)
	}
	bridge.Deliver([]browserbridge.Result{{ID: commands[0].ID, OK: true, Value: json.RawMessage(`[]`)}})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("admitted operation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("admitted operation did not settle")
	}
}
