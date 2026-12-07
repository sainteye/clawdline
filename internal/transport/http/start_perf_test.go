//go:build darwin || linux

package http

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
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestOwnedStartWakesSessionListImmediately(t *testing.T) {
	t.Setenv(projects.FixtureEnv, "")
	s, _ := automaticGeminiFixture(t)
	home := placesHome(t)
	registered := filepath.Join(home, "saved-project")
	if err := os.MkdirAll(registered, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectRegistry().Add([]string{registered}, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.readings = app.NewInventoryReading(func(ctx context.Context) session.Inventory {
		rows, _ := (mountAntigravityFixture(s).Terminal()).Inventory(ctx)
		return rows
	}, 0)

	subID, wake := s.lists().subscribe()
	defer s.lists().unsubscribe(subID)
	select {
	case <-wake:
	default:
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/places/"+projects.PlaceID(registered)+"/start/antigravity", nil)
	req.Header.Set("Idempotency-Key", "owned-immediate-wake")
	ctx := context.WithValue(req.Context(), accessKey{}, access{
		verdict: auth.Verdict{Allowed: true, Caps: auth.NewCaps(auth.Read, auth.Send), Device: "fixture-device"},
	})
	rec := httptest.NewRecorder()
	s.placeRoute(rec, req.WithContext(ctx))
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

func TestResumeRegisteredProjectDoesNotWaitForSessionDiscovery(t *testing.T) {
	t.Setenv(projects.FixtureEnv, "")
	s, _ := automaticGeminiFixture(t)
	home := placesHome(t)
	registered := filepath.Join(home, "resume-project")
	if err := os.MkdirAll(registered, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectRegistry().Add([]string{registered}, time.Now()); err != nil {
		t.Fatal(err)
	}
	var scans atomic.Int32
	s.readings = app.NewInventoryReading(func(context.Context) session.Inventory {
		scans.Add(1)
		time.Sleep(250 * time.Millisecond)
		return session.Inventory{Complete: true}
	}, 0)

	convID := "019a0000-0000-7000-8000-000000000001"
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/v1/places/%s/resume/codex/%s", projects.PlaceID(registered), convID), nil)
	req.Header.Set("Idempotency-Key", "resume-registered-fast")
	ctx := context.WithValue(req.Context(), accessKey{}, access{
		verdict: auth.Verdict{Allowed: true, Caps: auth.NewCaps(auth.Read, auth.Send), Device: "fixture-device"},
	})
	rec := httptest.NewRecorder()
	s.placeRoute(rec, req.WithContext(ctx))
	if scans.Load() != 0 {
		t.Fatalf("resume on registered Project ran %d full discovery scans, want 0 (status=%d body=%s)",
			scans.Load(), rec.Code, strings.TrimSpace(rec.Body.String()))
	}
}
