package projectsops

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/githubissues"
)

func TestTheGitHubConnectionIsChangedOnlyByThePerson(t *testing.T) {
	f := newRouterFixture(t, newTestService(t, Options{StateDir: t.TempDir()}))
	for _, path := range []string{"/v1/integrations/github", "/v1/integrations/github/device"} {
		for _, method := range []string{http.MethodPost, http.MethodDelete} {
			if rec := f.request(method, path, "", "", f.reader); rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s by a read-only device: %d %s", method, path, rec.Code, rec.Body)
			}
			if rec := f.request(method, path, "", "", f.machine); rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s by the machine token: %d %s", method, path, rec.Code, rec.Body)
			}
		}
		if rec := f.request(http.MethodGet, path, "", "", f.reader); rec.Code != http.StatusOK {
			t.Fatalf("reading %s was treated as a write: %d %s", path, rec.Code, rec.Body)
		}
	}
	// Disconnecting is a valid write for a paired sender and the owner.
	for _, token := range []string{f.sender, f.local} {
		if rec := f.request(http.MethodDelete, "/v1/integrations/github", "", "", token); rec.Code != http.StatusOK {
			t.Fatalf("authorized disconnect: %d %s", rec.Code, rec.Body)
		}
	}
}

func TestTheGitHubRoutesNeverAnswerASecret(t *testing.T) {
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"device_code": "device-secret", "user_code": "WXYZ-9876",
			"verification_uri": "https://github.com/login/device", "expires_in": 900, "interval": 5,
			"error": map[bool]string{true: "authorization_pending"}[r.URL.Path == "/login/oauth/access_token"]})
	}))
	defer github.Close()
	client := githubissues.NewClient()
	client.HTTP, client.OAuthURL, client.APIURL = github.Client(), github.URL, github.URL
	s := newTestService(t, Options{StateDir: t.TempDir()})
	s.githubConn = githubissues.NewConnection(client, filepath.Join(s.stateDir, "github"))
	f := newRouterFixture(t, s)
	defer s.StopGitHub()

	answer := func(method, path string) map[string]any {
		t.Helper()
		rec := f.request(method, path, "", "", f.local)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "device-secret") || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s answered %s with %q", method, path, rec.Body, rec.Header().Get("Cache-Control"))
		}
		var body map[string]any
		json.Unmarshal(rec.Body.Bytes(), &body)
		return body
	}
	if got := answer(http.MethodGet, "/v1/integrations/github"); got["state"] != "disconnected" {
		t.Fatalf("before connecting: %v", got)
	}
	started := answer(http.MethodPost, "/v1/integrations/github/device")
	if started["state"] != "pending" || started["user_code"] != "WXYZ-9876" {
		t.Fatalf("start: %v", started)
	}
	if again := answer(http.MethodPost, "/v1/integrations/github/device"); again["user_code"] != started["user_code"] {
		t.Fatalf("a second start issued %v", again)
	}
	if got := answer(http.MethodDelete, "/v1/integrations/github"); got["state"] != "disconnected" {
		t.Fatalf("after disconnecting: %v", got)
	}
}
