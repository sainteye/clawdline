package daemon

import ()

import (
	"image"
	_ "image/png"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
)

func TestDaemonProductLanguageIsIndependentOfAgentAndVoice(t *testing.T) {
	s := intOrchServer(t)
	if got := productLanguage(s); got != "en" {
		t.Fatalf("unset product language = %q", got)
	}
	if got := WorkRuntime(s).ProductLanguage(); got != "en" {
		t.Fatalf("unset decision push language = %q", got)
	}
	file := nextconfig.Open(s.cfg.Dir)
	if _, err := file.Set(map[string]any{"language": "zh-Hant", "voice_language": "ja"}); err != nil {
		t.Fatal(err)
	}
	if got := productLanguage(s); got != "en" {
		t.Fatalf("agent and voice language affected product language: %q", got)
	}
	if _, err := file.Set(map[string]any{"product_language": "fr-CA"}); err != nil {
		t.Fatal(err)
	}
	if got := productLanguage(s); got != "fr" {
		t.Fatalf("French product language = %q", got)
	}
	if got := WorkRuntime(s).ProductLanguage(); got != "fr" {
		t.Fatalf("decision push did not read the current product language: %q", got)
	}
	values, err := file.Read()
	if err != nil {
		t.Fatal(err)
	}
	if agent, _ := values.String("language"); agent != "zh-Hant" {
		t.Fatalf("agent language changed to %q", agent)
	}
	if voice, _ := values.String("voice_language"); voice != "ja" {
		t.Fatalf("voice language changed to %q", voice)
	}
	if _, err := file.Set(map[string]any{"product_language": "zh"}); err != nil {
		t.Fatal(err)
	}
	if got := productLanguage(s); got != "en" {
		t.Fatalf("ambiguous product language = %q", got)
	}
	if _, err := file.Set(map[string]any{"product_language": true}); err != nil {
		t.Fatal(err)
	}
	if got := productLanguage(s); got != "en" {
		t.Fatalf("wrong-shaped product language = %q", got)
	}
}

// pushServer is a Server over its own state directory, so nothing here shares a
// store with another test or with this machine.

// asDevice is a request the gate has already judged, which is the only way a
// handler behind it ever sees one.

// ---- the home-screen shell ----

func TestSplashPathIsAGeometryOrNothing(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAWDLINE_NEXT_WEB", root)
	h := intOrchServer(t).Handler()
	for path, want := range map[string][2]int{
		"/splash-1179x2556.png": {1179, 2556},
		"/splash-750x1334.png":  {750, 1334},
		"/splash-.png":          {},
		"/splash-1179.png":      {},
		"/splash-1179x.png":     {},
		"/splash-axb.png":       {},
		"/splash-1x2x3.png":     {},
		"/splash-1179x2556":     {},
		"/icon-192.png":         {},
		"/":                     {},
	} {
		rec := intOrchServe(h, intOrchRequest(http.MethodGet, path, "", "", "", ""))
		isPNG := rec.Code == http.StatusOK && rec.Header().Get("Content-Type") == "image/png"
		if want == [2]int{} {
			if isPNG {
				t.Errorf("%s was drawn as a launch image", path)
			}
			continue
		}
		got, _, err := image.DecodeConfig(rec.Body)
		if !isPNG || err != nil || got.Width != want[0] || got.Height != want[1] {
			t.Errorf("%s = %dx%d (HTTP %d, %v), want %v", path, got.Width, got.Height, rec.Code, err, want)
		}
	}
}

// TestTheLaunchImagesAreDrawnAndEverythingElsePassesThrough.
func TestTheLaunchImagesAreDrawnAndEverythingElsePassesThrough(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAWDLINE_NEXT_WEB", root)
	files := map[string]string{"index.html": "fixture index", "icon-192.png": "fixture icon", "manifest.webmanifest": "fixture manifest", "sw.js": "fixture worker"}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	handler := intOrchServer(t).Handler()
	rec := intOrchServe(handler, intOrchRequest(http.MethodGet, "/splash-750x1334.png", "", "", "", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("a launch image: %d %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Errorf("content type is %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=86400" {
		t.Errorf("cache control is %q", got)
	}
	bounds, _, err := image.DecodeConfig(rec.Body)
	if err != nil || bounds.Width != 750 || bounds.Height != 1334 {
		t.Errorf("the body is %dx%d (%v)", bounds.Width, bounds.Height, err)
	}

	// A geometry nobody has a screen of is a 404 rather than an allocation.
	rec = intOrchServe(handler, intOrchRequest(http.MethodGet, "/splash-99999x99999.png", "", "", "", ""))
	if rec.Code != http.StatusNotFound {
		t.Errorf("an impossible geometry: %d", rec.Code)
	}

	// And everything else is the console's.
	for name, content := range files {
		path := "/" + name
		if name == "index.html" {
			path = "/"
		}
		rec = intOrchServe(handler, intOrchRequest(http.MethodGet, path, "", "", "", ""))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), content) {
			t.Errorf("%s did not serve its console file: %d %s", path, rec.Code, rec.Body)
		}
	}
}

// TestTheShellsTypesAreRegistered. A manifest sent as text/plain is a home
// screen that installs without a name, and neither extension is in Go's own
// table.
func TestTheShellsTypesAreRegistered(t *testing.T) {
	t.Parallel()
	for ext, want := range map[string]string{
		".webmanifest": "application/manifest+json",
		".ico":         "image/x-icon",
	} {
		if got := mime.TypeByExtension(ext); !strings.HasPrefix(got, want) {
			t.Errorf("%s is %q, want %s…", ext, got, want)
		}
	}
}
