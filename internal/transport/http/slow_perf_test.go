package http

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/apiperformance"
	"github.com/sainteye/clawdline/internal/domain/auth"
)

type slowErrorReader struct {
	delay time.Duration
	err   error
	done  bool
}

func (r *slowErrorReader) Read([]byte) (int, error) {
	if !r.done {
		r.done = true
		time.Sleep(r.delay)
	}
	return 0, r.err
}

func parseStageMS(t *testing.T, detail, key string) int64 {
	t.Helper()
	re := regexp.MustCompile(`(?:^| )` + regexp.QuoteMeta(key) + `=([0-9]+)ms(?: |$)`)
	m := re.FindStringSubmatch(detail)
	if len(m) != 2 {
		t.Fatalf("stage %q not found in detail %q", key, detail)
	}
	v, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		t.Fatalf("parse %q in %q: %v", key, detail, err)
	}
	return v
}

func RunBrowserHostPollRouteExcludesIdleWaitAndKeepsRealWork(t *testing.T, mount MountBrowser) {
	rt := apiperformance.New(apiperformance.Options{Dir: t.TempDir(), Build: "test-perf"})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = rt.Close(ctx)
	}()
	s := paneServer(t, &pane{})
	s.cfg.Dir = t.TempDir()
	mount(s, s.cfg)
	stats := newRouteStats(time.Now())
	stats.performance.Store(rt)

	mux := http.NewServeMux()
	for _, rt := range s.routeTable() {
		if rt.Pattern == "/v1/browser/host/poll" {
			mux.HandleFunc(rt.Pattern, rt.handle)
			break
		}
	}
	handler := stats.countRoutes(mux, mux)

	// 1. Real browserHostPollRoute idle long-poll (>500ms) is hidden from
	// Inflight while waiting and excluded from RecentSlow on completion.
	pollCtx, cancel := context.WithTimeout(context.Background(), 550*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/browser/host/poll",
		bytes.NewBufferString(`{"mode":"isolated","version":"1.0"}`)).WithContext(
		context.WithValue(pollCtx, accessKey{}, access{machine: true}),
	)
	done := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		done <- rec.Code
	}()

	time.Sleep(150 * time.Millisecond)
	during, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query during poll wait: %v", err)
	}
	if len(during.Inflight) != 0 {
		t.Fatalf("expected waiting browserHostPollRoute hidden from Inflight, got %+v", during.Inflight)
	}
	if code := <-done; code != http.StatusOK {
		t.Fatalf("poll status = %d", code)
	}
	afterIdle, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query after idle poll: %v", err)
	}
	if len(afterIdle.RecentSlow) != 0 {
		t.Fatalf("expected idle browserHostPollRoute excluded from RecentSlow, got %+v", afterIdle.RecentSlow)
	}

	// 2. Real slow work / refusal on browserHostPollRoute is still captured.
	slowReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/browser/host/poll",
		&slowErrorReader{delay: 520 * time.Millisecond, err: errors.New("broken stream")})
	slowReq = slowReq.WithContext(context.WithValue(slowReq.Context(), accessKey{}, access{machine: true}))
	recSlow := httptest.NewRecorder()
	handler.ServeHTTP(recSlow, slowReq)
	if recSlow.Code != http.StatusRequestEntityTooLarge && recSlow.Code != http.StatusBadRequest {
		t.Fatalf("slow poll refusal status = %d", recSlow.Code)
	}
	afterSlow, err := rt.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatalf("Query after slow poll refusal: %v", err)
	}
	if len(afterSlow.RecentSlow) != 1 || afterSlow.RecentSlow[0].Route != "POST /v1/browser/host/poll" {
		t.Fatalf("expected real slow browserHostPollRoute error in RecentSlow, got %+v", afterSlow.RecentSlow)
	}
}

func TestRouteSessionSendStageTimingCoversBodyReceiptAndFinish(t *testing.T) {
	sendAccess := access{
		verdict: auth.Verdict{Allowed: true, Device: "phone", Caps: auth.NewCaps(auth.Read, auth.Send)},
	}
	newSendHarness := func(t *testing.T) (*Server, *apiperformance.Runtime, http.Handler) {
		t.Helper()
		rt := apiperformance.New(apiperformance.Options{Dir: t.TempDir(), Build: "test-send-stages"})
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = rt.Close(ctx)
		})
		s := paneServer(t, waitingPane("%1", "ready"))
		stats := newRouteStats(time.Now())
		stats.performance.Store(rt)
		mux := http.NewServeMux()
		mux.HandleFunc("/v1/sessions/", s.sessionAction)
		return s, rt, stats.countRoutes(mux, mux)
	}

	t.Run("slow body read failure attributes time to body", func(t *testing.T) {
		_, rt, handler := newSendHarness(t)
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/sessions/%251/send",
			&slowErrorReader{delay: 530 * time.Millisecond, err: io.ErrUnexpectedEOF})
		req = req.WithContext(context.WithValue(req.Context(), accessKey{}, sendAccess))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
		}
		snap, err := rt.Query(context.Background(), 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.RecentSlow) != 1 {
			t.Fatalf("expected 1 slow row, got %+v", snap.RecentSlow)
		}
		detail := snap.RecentSlow[0].Detail
		if bodyMS := parseStageMS(t, detail, "body"); bodyMS < 500 {
			t.Fatalf("expected body>=500ms in %q", detail)
		}
		if receiptMS := parseStageMS(t, detail, "receipt"); receiptMS > 50 {
			t.Fatalf("expected receipt<=50ms in %q", detail)
		}
		_ = parseStageMS(t, detail, "finish")
	})

	t.Run("receipt wait then replay attributes time to receipt", func(t *testing.T) {
		s, rt, handler := newSendHarness(t)
		raw := []byte(`{"text":"hello"}`)
		key := store.ReceiptKey{Scope: scopeSessions, Actor: "phone", Key: "slow-replay-key"}
		digest := requestDigest([]byte(http.MethodPost), []byte("/v1/sessions/%251/send"), raw)
		claim, err := s.store.ClaimReceipt(context.Background(), key, digest, store.ReceiptPolicy{Window: sessionReceiptWindow}, time.Now())
		if err != nil || claim.Outcome != store.ReceiptNew {
			t.Fatalf("seed ClaimReceipt: %+v %v", claim, err)
		}
		go func() {
			time.Sleep(550 * time.Millisecond)
			_ = s.store.CompleteReceipt(context.Background(), key, store.ReceiptAnswer{
				Status: http.StatusOK,
				Body:   []byte(`{"ok":true,"id":"%1","action":"typed"}`),
			})
		}()

		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/sessions/%251/send", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "slow-replay-key")
		req = req.WithContext(context.WithValue(req.Context(), accessKey{}, sendAccess))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Header().Get("Idempotent-Replayed") != "true" {
			t.Fatalf("expected replayed 200, got %d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
		}
		snap, err := rt.Query(context.Background(), 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.RecentSlow) != 1 {
			t.Fatalf("expected 1 slow row, got %+v", snap.RecentSlow)
		}
		detail := snap.RecentSlow[0].Detail
		if receiptMS := parseStageMS(t, detail, "receipt"); receiptMS < 500 {
			t.Fatalf("expected receipt>=500ms in %q", detail)
		}
		if bodyMS := parseStageMS(t, detail, "body"); bodyMS > 100 {
			t.Fatalf("expected body<=100ms in %q", detail)
		}
	})

	t.Run("receipt wait then cancel attributes time to receipt", func(t *testing.T) {
		s, rt, handler := newSendHarness(t)
		raw := []byte(`{"text":"hello"}`)
		key := store.ReceiptKey{Scope: scopeSessions, Actor: "phone", Key: "slow-cancel-key"}
		digest := requestDigest([]byte(http.MethodPost), []byte("/v1/sessions/%251/send"), raw)
		claim, err := s.store.ClaimReceipt(context.Background(), key, digest, store.ReceiptPolicy{Window: sessionReceiptWindow}, time.Now())
		if err != nil || claim.Outcome != store.ReceiptNew {
			t.Fatalf("seed ClaimReceipt: %+v %v", claim, err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 550*time.Millisecond)
		defer cancel()
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/sessions/%251/send", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "slow-cancel-key")
		req = req.WithContext(context.WithValue(ctx, accessKey{}, sendAccess))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		snap, err := rt.Query(context.Background(), 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.RecentSlow) != 1 {
			t.Fatalf("expected 1 slow row, got %+v", snap.RecentSlow)
		}
		if !snap.RecentSlow[0].Cancelled {
			t.Fatalf("expected Cancelled=true, got %+v", snap.RecentSlow[0])
		}
		detail := snap.RecentSlow[0].Detail
		if receiptMS := parseStageMS(t, detail, "receipt"); receiptMS < 500 {
			t.Fatalf("expected receipt>=500ms in %q", detail)
		}
		if !strings.Contains(detail, "cg=0ms finish=0ms") {
			t.Fatalf("expected separate cg and finish stages in %q", detail)
		}
	})
}
