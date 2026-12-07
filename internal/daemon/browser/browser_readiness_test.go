package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/browserbridge"
)

func TestBrowserStatusAdvertisesNavigationWithoutGrantingBrowserUse(t *testing.T) {
	s := newTestBrowser(t)
	f := newBrowserFixture(t, s)
	req := f.person(http.MethodGet, "/v1/browser/status", "", f.read)
	response := httptest.NewRecorder()
	f.h.ServeHTTP(response, req)
	var status struct {
		Navigate bool `json:"person_navigate"`
		Enabled  bool `json:"enabled"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !status.Navigate || status.Enabled {
		t.Fatalf("navigation capability changed automatic permission: %d %s", response.Code, response.Body)
	}
}

func TestBrowserSetupSeesAnIsolatedHostBeforePermissionIsGranted(t *testing.T) {
	s := newTestBrowser(t)
	f := newBrowserFixture(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	poll := f.agent(http.MethodPost, "/v1/browser/host/poll", `{"mode":"isolated","version":"setup-test"}`).WithContext(ctx)
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { f.h.ServeHTTP(response, poll); close(done) }()
	deadline := time.Now().Add(time.Second)
	for {
		rec := httptest.NewRecorder()
		req := f.person(http.MethodGet, "/v1/browser/setup", "", f.read)
		f.h.ServeHTTP(rec, req)
		var setup struct {
			Connected, Enabled bool
			Mode               string
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &setup); err != nil {
			t.Fatal(err)
		}
		if setup.Enabled || setup.Mode != "native" {
			t.Fatalf("probe granted permission: %s", rec.Body)
		}
		if setup.Connected {
			break
		}
		select {
		case <-done:
			t.Fatalf("setup host was rejected: %d %s", response.Code, response.Body)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("setup never observed transport readiness")
		}
		time.Sleep(time.Millisecond)
	}
	policy, err := s.Policy()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Profiles().DoSession(context.Background(), "c1", "open", json.RawMessage(`{"url":"https://example.com"}`), policy, "", false); err != browserbridge.NativeTools {
		t.Fatalf("readiness changed automatic permission: %v", err)
	}
	cancel()
	<-done
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"commands":[]`) {
		t.Fatalf("probe got commands: %d %s", response.Code, response.Body)
	}
	wrong := httptest.NewRecorder()
	probe, cancelProbe := context.WithCancel(context.Background())
	cancelProbe()
	req := f.agent(http.MethodPost, "/v1/browser/host/poll", `{"mode":"user_chrome"}`).WithContext(probe)
	f.h.ServeHTTP(wrong, req)
	if wrong.Code != http.StatusOK {
		t.Fatalf("a connected usual-Chrome host cannot report readiness independently: %d", wrong.Code)
	}
}

func TestBrowserExtensionUpdateIsReadableWithoutControl(t *testing.T) {
	for _, tc := range []struct {
		name, version, folder string
		outdated, pollNotice  bool
	}{
		{"old stable", "0.5.0", "stable", true, true},
		{"old revision", "0.5.0", "revision", true, false},
		{"newer stable", "99.0.0", "stable", false, false},
		{"unknown", "unknown", "stable", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestBrowser(t)
			f := newBrowserFixture(t, s)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			info, err := json.Marshal(browserbridge.HostInfo{Mode: "user_chrome", Version: tc.version, Folder: tc.folder})
			if err != nil {
				t.Fatal(err)
			}
			pollReq := f.agent(http.MethodPost, "/v1/browser/host/poll", string(info)).WithContext(ctx)
			poll := httptest.NewRecorder()
			f.h.ServeHTTP(poll, pollReq)
			var hostReply struct {
				ExtensionOutdated bool `json:"extension_outdated"`
			}
			if err := json.Unmarshal(poll.Body.Bytes(), &hostReply); err != nil || poll.Code != http.StatusOK || hostReply.ExtensionOutdated != tc.pollNotice {
				t.Fatalf("host poll: %d %s (%v)", poll.Code, poll.Body, err)
			}

			view := httptest.NewRecorder()
			req := f.person(http.MethodGet, "/v1/browser/status", "", f.read)
			f.h.ServeHTTP(view, req)
			var status struct {
				Profiles map[string]struct {
					Connected         bool `json:"connected"`
					ExtensionOutdated bool `json:"extension_outdated"`
				} `json:"profiles"`
			}
			err = json.Unmarshal(view.Body.Bytes(), &status)
			chrome := status.Profiles["user_chrome"]
			if err != nil || view.Code != http.StatusOK || !chrome.Connected || chrome.ExtensionOutdated != tc.outdated {
				t.Fatalf("read-only settings status: %d %s (%v)", view.Code, view.Body, err)
			}
		})
	}
}
