package browser

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/browserlaunch"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/config"
)

func TestBrowserPrepareRequiresAPersonAndOnlyWritesItsOwnPayload(t *testing.T) {
	dir := t.TempDir()
	s := New(config.Config{Dir: dir, Port: 7757})
	if _, err := nextconfig.Open(dir).Set(map[string]any{"browser_mode": "user_chrome"}); err != nil {
		t.Fatal(err)
	}
	f := newBrowserFixture(t, s)
	device := func(method, body, token string) *http.Request {
		return f.person(method, "/v1/browser/prepare", body, token)
	}
	for _, req := range []*http.Request{device("POST", "{}", f.read), f.agent("POST", "/v1/browser/prepare", "{}")} {
		if rec := f.serve(req); rec.Code != http.StatusForbidden {
			t.Fatalf("unauthorized: %d %s", rec.Code, rec.Body)
		}
	}
	if rec := f.serve(device("POST", "{}", "")); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(browserlaunch.ExtensionDir(dir)); !os.IsNotExist(err) {
		t.Fatal("refused request wrote payload")
	}
	if rec := f.serve(device("POST", `{"directory":"/tmp/other"}`, f.send)); rec.Code != http.StatusBadRequest {
		t.Fatalf("arbitrary path: %d", rec.Code)
	}
	if rec := f.serve(device("GET", "", f.send)); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET wrote payload: %d", rec.Code)
	}
	rec := f.serve(device("POST", "{}", f.send))
	if rec.Code != http.StatusOK {
		t.Fatalf("prepare: %d %s", rec.Code, rec.Body)
	}
	var got browserlaunch.PreparedExtension
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(got.Directory, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"browser-host-user-chrome.sh", "chrome-profile"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("preparation touched %s", name)
		}
	}
	if _, err := nextconfig.Open(dir).Set(map[string]any{"browser_mode": "native"}); err != nil {
		t.Fatal(err)
	}
	if rec := f.serve(device("POST", "{}", f.send)); rec.Code != http.StatusOK {
		t.Fatalf("preparation incorrectly depends on automatic selection: %d %s", rec.Code, rec.Body)
	}
}

// The guide's Connect button registers the usual Chrome's host for the
// stable folder's ID, only for a person who may send.
func TestBrowserConnectRegistersTheStableFoldersHostForAPerson(t *testing.T) {
	dir := t.TempDir()
	chrome := filepath.Join(t.TempDir(), "Chrome")
	previous := userChromeDirectory
	userChromeDirectory = func() (string, error) { return chrome, nil }
	t.Cleanup(func() { userChromeDirectory = previous })
	s := New(config.Config{Dir: dir, Port: 7757})
	f := newBrowserFixture(t, s)
	device := func(method, body, token string) *http.Request {
		return f.person(method, "/v1/browser/connect", body, token)
	}
	manifest := filepath.Join(chrome, "NativeMessagingHosts", browserlaunch.HostName+".json")
	for _, req := range []*http.Request{device("POST", "{}", f.read), f.agent("POST", "/v1/browser/connect", "{}")} {
		if rec := f.serve(req); rec.Code != http.StatusForbidden {
			t.Fatalf("unauthorized: %d %s", rec.Code, rec.Body)
		}
	}
	if _, err := os.Stat(manifest); !os.IsNotExist(err) {
		t.Fatal("a refused press registered a host")
	}
	if rec := f.serve(device("POST", `{"extension_id":"aaaa"}`, f.send)); rec.Code != http.StatusBadRequest {
		t.Fatalf("a chosen id was accepted: %d", rec.Code)
	}
	rec := f.serve(device("POST", "{}", f.send))
	if rec.Code != http.StatusOK {
		t.Fatalf("connect: %d %s", rec.Code, rec.Body)
	}
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	stable, _ := filepath.EvalSymlinks(browserlaunch.StableExtensionDir(dir))
	want := "chrome-extension://" + browserlaunch.UnpackedExtensionID(stable) + "/"
	if !strings.Contains(string(data), want) {
		t.Fatalf("host manifest %s does not allow %s", data, want)
	}
}
