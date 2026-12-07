package http

import (
	"context"
	"image"
	_ "image/png"
	"mime"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/auth"
)

func TestDaemonProductLanguageIsIndependentOfAgentAndVoice(t *testing.T) {
	s := pushServer(t)
	if got := s.productLanguage(); got != "en" {
		t.Fatalf("unset product language = %q", got)
	}
	if got := s.participation().ProductLanguage(); got != "en" {
		t.Fatalf("unset decision push language = %q", got)
	}
	file := nextconfig.Open(s.cfg.Dir)
	if _, err := file.Set(map[string]any{"language": "zh-Hant", "voice_language": "ja"}); err != nil {
		t.Fatal(err)
	}
	if got := s.productLanguage(); got != "en" {
		t.Fatalf("agent and voice language affected product language: %q", got)
	}
	if _, err := file.Set(map[string]any{"product_language": "fr-CA"}); err != nil {
		t.Fatal(err)
	}
	if got := s.productLanguage(); got != "fr" {
		t.Fatalf("French product language = %q", got)
	}
	if got := s.participation().ProductLanguage(); got != "fr" {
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
	if got := s.productLanguage(); got != "en" {
		t.Fatalf("ambiguous product language = %q", got)
	}
	if _, err := file.Set(map[string]any{"product_language": true}); err != nil {
		t.Fatal(err)
	}
	if got := s.productLanguage(); got != "en" {
		t.Fatalf("wrong-shaped product language = %q", got)
	}
}

// pushServer is a Server over its own state directory, so nothing here shares a
// store with another test or with this machine.
func pushServer(t *testing.T) *Server {
	t.Helper()
	return &Server{cfg: config.Config{Dir: filepath.Join(t.TempDir(), "clawdline-next")}}
}

// asDevice is a request the gate has already judged, which is the only way a
// handler behind it ever sees one.
func asDevice(r *http.Request, device string, local bool) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), accessKey{}, access{
		verdict: auth.Verdict{Allowed: true, Device: device, Local: local, Caps: auth.NewCaps(auth.Read)},
	}))
}

// ---- the home-screen shell ----

func TestSplashPathIsAGeometryOrNothing(t *testing.T) {
	t.Parallel()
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
		w, h, ok := splashPath(path)
		if want == [2]int{} {
			if ok {
				t.Errorf("%s was read as %dx%d", path, w, h)
			}
			continue
		}
		if !ok || w != want[0] || h != want[1] {
			t.Errorf("%s = %dx%d (%v), want %v", path, w, h, ok, want)
		}
	}
}

// TestTheLaunchImagesAreDrawnAndEverythingElsePassesThrough.
func TestTheLaunchImagesAreDrawnAndEverythingElsePassesThrough(t *testing.T) {
	t.Parallel()
	s := &Server{}
	reached := 0
	handler := s.withPWA(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		w.WriteHeader(http.StatusTeapot)
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/splash-750x1334.png", nil))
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
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/splash-99999x99999.png", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("an impossible geometry: %d", rec.Code)
	}

	// And everything else is the console's.
	for _, path := range []string{"/", "/icon-192.png", "/manifest.webmanifest", "/sw.js"} {
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusTeapot {
			t.Errorf("%s was answered here rather than by the console: %d", path, rec.Code)
		}
	}
	if reached != 4 {
		t.Errorf("the console was reached %d times, want 4", reached)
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

// TestABrowserOnThisMachinesOwnNetworkKeepsItsOwnOrigin is the road that must
// not move.
//
