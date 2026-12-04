package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/domain/apiperformance"
)

func TestBrowserBridgeLongPollExcludesIdleWaitAndNoteSlowDetailAttachesStages(t *testing.T) {
	rt := apiperformance.New(apiperformance.Options{Dir: t.TempDir(), Build: "test-perf"})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = rt.Close(ctx)
	}()
	stats := newRouteStats(time.Now())
	stats.performance.Store(rt)

	// Real browserbridge.Bridge verifies that actual idle long-poll waiting
	// (> SlowThresholdMS) inside Bridge.Poll is subtracted.
	bridge := browserbridge.New(nil)

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/browser/host/poll", func(w http.ResponseWriter, r *http.Request) {
		pollCtx, cancel := context.WithTimeout(r.Context(), 550*time.Millisecond)
		defer cancel()
		_ = bridge.Poll(pollCtx, browserbridge.HostInfo{Mode: "isolated", Version: "1.0"})
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"commands":[]}`))
	})
	mux.HandleFunc("/v1/orchestrator/inventory", func(w http.ResponseWriter, r *http.Request) {
		noteSlowDetail(r, "repo=2ms ledger=10ms rows=510ms sel=3 tot=10")
		time.Sleep(515 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	handler := stats.countRoutes(mux, mux)

	recPoll := httptest.NewRecorder()
	handler.ServeHTTP(recPoll, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/browser/host/poll", nil))
	if recPoll.Code != http.StatusOK {
		t.Fatalf("poll status = %d", recPoll.Code)
	}

	recInv := httptest.NewRecorder()
	handler.ServeHTTP(recInv, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/v1/orchestrator/inventory", nil))
	if recInv.Code != http.StatusOK {
		t.Fatalf("inventory status = %d", recInv.Code)
	}

	reading, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(reading.RecentSlow) != 1 {
		t.Fatalf("expected only real slow inventory row (idle long-poll excluded), got %d: %+v", len(reading.RecentSlow), reading.RecentSlow)
	}
	row := reading.RecentSlow[0]
	if row.Route != "GET /v1/orchestrator/inventory" || row.Detail != "repo=2ms ledger=10ms rows=510ms sel=3 tot=10" {
		t.Fatalf("slow row mismatch: %+v", row)
	}
}
