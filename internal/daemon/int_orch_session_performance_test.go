package daemon

import ()

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func intOrchPerfTinyPNGDataURL(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// One HTTP write to a Session must resolve its target from a single Fresh scan
// across pin admission, the ordinary-shell gate, codegraph preflight and the
// action itself, rather than scanning the machine 2-4 times in a row.
func TestSessionWritesAndReadsAvoidDuplicateScans(t *testing.T) {
	if ownrecords.ProcessStart(os.Getpid()).IsZero() {
		t.Skip("this platform has no kernel process-start reader")
	}
	p := &intOrchPane{item: session.Session{
		ID: "%19", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		PID: os.Getpid(), State: session.StateIdle, ConversationID: "conv-19", CWD: t.TempDir(),
	}}
	p.delay = 30 * time.Millisecond
	s := intOrchPaneServer(t, p)
	local, _ := intOrchTokens(t, s)
	httptransport.SetCloudLine(s.cfg.Dir, intOrchCloudLine{machine: "mac_a"})
	t.Cleanup(func() { httptransport.SetCloudLine(s.cfg.Dir, nil) })
	handler := s.Handler()
	ctx := t.Context()
	inv := s.freshReading(ctx)
	items := inv.Assistants()
	if len(items) != 1 {
		t.Fatalf("assistant reading: %+v", inv)
	}
	gen := observeExecutions(s, ctx, inv, items, []ownrecords.Live{daemonports.SessionLive(items[0])})["%19"]
	if gen == "" {
		t.Fatal("no generation for the pane")
	}

	picBody, _ := json.Marshal(map[string]any{"text": "hi", "images": []string{intOrchPerfTinyPNGDataURL(t)}})
	cases := []struct {
		name      string
		method    string
		path      string
		body      string
		pinned    bool
		wantScans int32
	}{
		{"local send", http.MethodPost, "/v1/sessions/%2519/send", `{"text":"hello"}`, false, 1},
		{"pinned send", http.MethodPost, "/v1/sessions/%2519/send", `{"text":"hello"}`, true, 1},
		{"pinned image send", http.MethodPost, "/v1/sessions/%2519/send", string(picBody), true, 1},
		{"local interrupt", http.MethodPost, "/v1/sessions/%2519/interrupt", `{}`, false, 1},
		{"pinned interrupt", http.MethodPost, "/v1/sessions/%2519/interrupt", `{}`, true, 1},
		{"pinned title", http.MethodPost, "/v1/sessions/%2519/title", `{"title":"Work"}`, true, 1},
		// The screen and to-do routes can refresh the shared display reading.
		{"pinned screen read", http.MethodGet, "/v1/sessions/%2519/screen", "", true, 1},
		{"pinned skills read", http.MethodGet, "/v1/sessions/%2519/skills", "", true, 0},
		{"pinned todos read", http.MethodGet, "/v1/sessions/%2519/todos", "", true, 1},
		{"pinned links read", http.MethodGet, "/v1/sessions/%2519/links", "", true, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s.freshReading(t.Context())
			p.asked.Store(0)
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Host = "127.0.0.1:7757"
			req.Header.Set("Authorization", "Bearer "+local)
			if tc.method == http.MethodPost {
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Idempotency-Key", "k-"+tc.name)
			}
			if tc.pinned {
				req.Header.Set("X-Clawdline-Target-Machine", "mac_a")
				req.Header.Set("X-Clawdline-Execution-Generation", gen)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code >= 400 {
				t.Fatalf("%s returned %d: %s", tc.name, rec.Code, rec.Body.String())
			}
			if got := p.asked.Load(); got > tc.wantScans || tc.method == http.MethodPost && got != tc.wantScans {
				t.Fatalf("%s ran %d machine scan(s), want %d", tc.name, got, tc.wantScans)
			}
		})
	}
}
