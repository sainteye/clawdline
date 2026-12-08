package daemon

import ()

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/sessionfeatures"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// slowPane is a pane whose listing answers after delay — iTerm2's list Apple
// Event on a busy machine, which every pinned read used to wait behind.
type intSessSlowPane struct {
	*intSessPane
	delay time.Duration
	asked atomic.Int32
}

func (p *intSessSlowPane) Inventory(ctx context.Context) (session.Inventory, error) {
	p.asked.Add(1)
	select {
	case <-time.After(p.delay):
	case <-ctx.Done():
	}
	inv, err := p.intSessPane.Inventory(ctx)
	inv.Provenance = "tmux"
	return inv, err
}

func intSessPinned(method, target, gen string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	req.Header.Set("X-Clawdline-Target-Machine", "mac_a")
	req.Header.Set("X-Clawdline-Execution-Generation", gen)
	return req
}

func intSessPinnedFixture(t *testing.T) (*Server, *intSessSlowPane, string) {
	t.Helper()
	if ownrecords.ProcessStart(os.Getpid()).IsZero() {
		t.Skip("kernel process-start evidence unavailable")
	}
	srv := intSessNew(t)
	pane := &intSessSlowPane{intSessPane: &intSessPane{s: session.Session{
		ID: "%19", Assistant: session.AssistantClaude, Backend: session.BackendTmux,
		ConversationID: "45000000-0000-4000-8000-000000000001", CWD: t.TempDir(),
		State: session.StateIdle, PID: os.Getpid(),
	}}, delay: 50 * time.Millisecond}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	record := transcript.ClaudePath(home, pane.s.CWD, pane.s.ConversationID)
	if err := os.MkdirAll(filepath.Dir(record), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, []byte("{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":\"Name this session\"}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv.intSessConfigureInventory(app.Inventory{Terminals: []ports.TerminalHost{pane}, Screen: pane})
	intSessSetExecutionMachine(t, srv, "mac_a")
	initial := srv.freshReading(t.Context())
	gen := CloudObserveExecutions(srv, t.Context(), initial, initial.Assistants())[pane.s.ID]
	if gen == "" || pane.asked.Load() != 1 {
		t.Fatalf("pinned fixture did not see its first execution: generation=%q scans=%d", gen, pane.asked.Load())
	}
	return srv, pane, gen
}

func TestPinnedSmartTitleRefusesAReusedExecutionAfterNaming(t *testing.T) {
	srv, pane, gen := intSessPinnedFixture(t)
	named := false
	features := intProvMountSessionFeatures(t, srv, sessionfeatures.Options{
		NameSession: func(context.Context, string, string) (string, error) {
			pane.mu.Lock()
			pane.s.PID = 0
			pane.mu.Unlock()
			named = true
			return "A title for the old execution", nil
		},
	})
	if _, err := features.SaveSessionTitle(pane.s, "Original title", time.Now()); err != nil {
		t.Fatal(err)
	}
	req := intSessPinned(http.MethodPost, "/v1/sessions/%2519/smart-title", gen)
	req.Header.Set("Idempotency-Key", "pinned-title")
	rec := httptest.NewRecorder()
	srv.intSessReadRoute(rec, req)
	if !named || rec.Code != http.StatusServiceUnavailable || intSessCodeOf(t, rec) != "execution_source_unknown" {
		t.Errorf("pinned smart title: named=%v HTTP %d %s", named, rec.Code, rec.Body)
	}
	titles := features.WithOwnSessionTitles(ownrecords.Snapshot{}, time.Now()).Titles
	if len(titles) != 1 || titles[0].Title != "Original title" {
		t.Fatalf("the title changed after the pinned process disappeared: %+v", titles)
	}
}

func TestPinnedTranscriptHandlerReusesTheRecentScan(t *testing.T) {
	srv, pane, gen := intSessPinnedFixture(t)
	for _, tc := range []struct {
		id, generation, code string
		status               int
	}{
		{"%2519", gen, "", http.StatusOK},
		{"%2519", "outdated-generation", "execution_generation_changed", http.StatusConflict},
		{"%2520", gen, "execution_target_missing", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		req := intSessPinned(http.MethodGet, "/v1/transcript?session="+tc.id, tc.generation)
		srv.intSessReadRoute(rec, req)
		if rec.Code != tc.status || (tc.code != "" && intSessCodeOf(t, rec) != tc.code) {
			t.Errorf("pinned transcript %s: HTTP %d %s, want %d %q", tc.id, rec.Code, rec.Body, tc.status, tc.code)
		}
		if tc.status == http.StatusOK {
			var page contract.TranscriptPage
			if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || page.ID != pane.s.ID ||
				page.Evidence != contract.EvidenceTranscript || len(page.Entries) != 1 || page.Entries[0].Text != "Name this session" {
				t.Errorf("pinned transcript did not return the record: %s (%v)", rec.Body, err)
			}
		}
	}
	if got := pane.asked.Load(); got != 1 {
		t.Fatalf("pinned transcript requests took %d scans including the initial one, want 1", got)
	}
}
