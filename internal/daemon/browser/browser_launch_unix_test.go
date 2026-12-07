//go:build darwin || linux

package browser

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/config"
)

// The setup guide's two routes, with a shell script standing in for Chromium
// so no browser starts.
func TestTheSetupGuideFindsAndStartsClawdlinesChromium(t *testing.T) {
	dir := t.TempDir()
	s := New(config.Config{Dir: dir, Port: 7792})
	f := newBrowserFixture(t, s)
	ran := filepath.Join(t.TempDir(), "ran")
	fake := filepath.Join(t.TempDir(), "chromium")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\ntouch '"+ran+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	chromium := ""
	was := findChromium
	findChromium = func() string { return chromium }
	t.Cleanup(func() { findChromium = was })

	setup := func() map[string]any {
		rec := httptest.NewRecorder()
		f.h.ServeHTTP(rec, f.person(http.MethodGet, "/v1/browser/setup", "", f.read))
		if rec.Code != http.StatusOK {
			t.Fatalf("setup: %d %s", rec.Code, rec.Body)
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}

	got := setup()
	if got["chromium_found"] != false || got["connected"] != false || got["install_command"] != "npx playwright install chromium" || got["profile"] != filepath.Join(dir, "chrome-profile") {
		t.Fatalf("no Chromium: %v", got)
	}
	rec := f.serve(f.person(http.MethodPost, "/v1/browser/launch", "{}", f.send))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"browser_chromium_missing"`) || !strings.Contains(rec.Body.String(), "npx playwright install chromium") {
		t.Fatalf("missing Chromium: %d %s", rec.Code, rec.Body)
	}

	chromium = fake
	if got := setup(); got["chromium_found"] != true || got["chromium"] != fake {
		t.Fatalf("found: %v", got)
	}
	for _, refused := range []*http.Request{
		f.person(http.MethodPost, "/v1/browser/launch", "", f.read),
		f.agent(http.MethodPost, "/v1/browser/launch", ""),
	} {
		if rec := f.serve(refused); rec.Code != http.StatusForbidden {
			t.Fatalf("a reader or the machine started Chromium: %d %s", rec.Code, rec.Body)
		}
	}
	if rec := f.serve(f.person(http.MethodPost, "/v1/browser/launch", `{"browser":"/bin/sh"}`, f.send)); rec.Code != http.StatusBadRequest {
		t.Fatalf("a body naming a binary was accepted: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a refused launch ran Chromium")
	}
	rec = f.serve(f.person(http.MethodPost, "/v1/browser/launch", "", f.send))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pid"`) {
		t.Fatalf("launch: %d %s", rec.Code, rec.Body)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(ran); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stand-in Chromium never ran")
		}
	}
	launcher, _ := os.ReadFile(filepath.Join(dir, "browser-host.sh"))
	if !strings.Contains(string(launcher), "CLAWDLINE_NEXT_PORT=7792") {
		t.Fatalf("launcher %q", launcher)
	}
	if rec := f.serve(f.person(http.MethodGet, "/v1/browser/setup", "", "")); rec.Code != http.StatusUnauthorized {
		t.Fatalf("an unauthenticated read: %d %s", rec.Code, rec.Body)
	}
}
