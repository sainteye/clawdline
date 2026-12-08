//go:build darwin || linux

package daemon

import ()

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestIntSessOwnedStartWakesSessionListImmediately(t *testing.T) {
	t.Setenv(projects.FixtureEnv, "")
	s, _ := intSessStartFixture(t)
	home := intSessProjectHome(t)
	registered := filepath.Join(home, "saved-project")
	if err := os.MkdirAll(registered, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := ProjectRegistry(s).Add([]string{registered}, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.intSessConfigureInventory(app.Inventory{Terminals: []ports.TerminalHost{s.ext.antigravity.Terminal()}})

	subID, wake := lists(s).subscribe()
	defer lists(s).unsubscribe(subID)
	select {
	case <-wake:
	default:
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/places/"+projects.PlaceID(registered)+"/start/antigravity", nil)
	req.Header.Set("Idempotency-Key", "owned-immediate-wake")
	rec := httptest.NewRecorder()
	s.intSessReadRoute(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start = %d %s", rec.Code, rec.Body.String())
	}
	t0 := time.Now()
	select {
	case <-wake:
		if took := time.Since(t0); took > 400*time.Millisecond {
			t.Fatalf("SSE list woke too slowly after owned start: %s", took)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("SSE list did not wake promptly after owned start")
	}
}

func TestIntSessResumeRegisteredProjectDoesNotWaitForSessionDiscovery(t *testing.T) {
	t.Setenv(projects.FixtureEnv, "")
	t.Setenv("PATH", t.TempDir())
	s := intSessNew(t)
	home := intSessProjectHome(t)
	registered := filepath.Join(home, "resume-project")
	if err := os.MkdirAll(registered, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := ProjectRegistry(s).Add([]string{registered}, time.Now()); err != nil {
		t.Fatal(err)
	}
	var scans atomic.Int32
	s.intSessConfigureInventory(app.Inventory{Process: intSessProcessFunc(func(context.Context) (session.Inventory, error) {
		scans.Add(1)
		time.Sleep(250 * time.Millisecond)
		return session.Inventory{Complete: true}, nil
	})})

	convID := "019a0000-0000-7000-8000-000000000001"
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/v1/places/%s/resume/codex/%s", projects.PlaceID(registered), convID), nil)
	req.Header.Set("Idempotency-Key", "resume-registered-fast")
	rec := httptest.NewRecorder()
	s.intSessReadRoute(rec, req)
	if scans.Load() != 0 {
		t.Fatalf("resume on registered Project ran %d full discovery scans, want 0 (status=%d body=%s)",
			scans.Load(), rec.Code, strings.TrimSpace(rec.Body.String()))
	}
}
