package daemon

import (
	"bytes"
	"context"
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
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type intCoreSlowErrorReader struct {
	delay time.Duration
	err   error
	done  bool
}

func (r *intCoreSlowErrorReader) Read([]byte) (int, error) {
	if !r.done {
		r.done = true
		time.Sleep(r.delay)
	}
	return 0, r.err
}

func intCoreParseStageMS(t *testing.T, detail, key string) int64 {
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

// The session writer receives a buffered body in production. Inject a read
// failure at the writer itself while keeping the actual route stats and gate.
type intCoreSessionBodyFailure struct{ handle http.HandlerFunc }

func (intCoreSessionBodyFailure) Routes() []httptransport.RouteSpec { return nil }

func (m intCoreSessionBodyFailure) HandleRawPath(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost || httptransport.RoutePath(r) != "/v1/sessions/%251/send" {
		return false
	}
	_ = r.Body.Close()
	r.Body = io.NopCloser(&intCoreSlowErrorReader{delay: 530 * time.Millisecond, err: io.ErrUnexpectedEOF})
	m.handle(w, r)
	return true
}

func TestRouteSessionSendStageTimingCoversBodyReceiptAndFinish(t *testing.T) {
	newSendHarness := func(t *testing.T) (*Server, *apiperformance.Runtime, http.Handler, string, string) {
		t.Helper()
		s := intSessPaneServer(t, intSessWaitingPane("%1", "ready"))
		t.Cleanup(s.StartAPIPerformance(t.Context()))
		id, token := intSessDevice(t, s, "phone", true)
		return s, s.APIPerformanceRuntime(), s.Handler(), id, token
	}

	t.Run("slow body read failure attributes time to body", func(t *testing.T) {
		s, rt, _, _, token := newSendHarness(t)
		sessionRoutes := s.sessionService().(httptransport.RouteModule).Routes()
		var handle http.HandlerFunc
		for _, spec := range sessionRoutes {
			if spec.Pattern == "/v1/sessions/" {
				handle = spec.Handle
				break
			}
		}
		if handle == nil {
			t.Fatal("session action route is missing")
		}
		httptransport.WithRouteModule(intCoreSessionBodyFailure{handle})(s.Server)
		handler := s.Handler()
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/sessions/%251/send", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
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
		if bodyMS := intCoreParseStageMS(t, detail, "body"); bodyMS < 500 {
			t.Fatalf("expected body>=500ms in %q", detail)
		}
		if receiptMS := intCoreParseStageMS(t, detail, "receipt"); receiptMS > 50 {
			t.Fatalf("expected receipt<=50ms in %q", detail)
		}
		_ = intCoreParseStageMS(t, detail, "finish")
	})

	t.Run("receipt wait then replay attributes time to receipt", func(t *testing.T) {
		s, rt, handler, id, token := newSendHarness(t)
		raw := []byte(`{"text":"hello"}`)
		key := store.ReceiptKey{Scope: "sessions", Actor: id, Key: "slow-replay-key"}
		digest := httptransport.RequestDigest([]byte(http.MethodPost), []byte("/v1/sessions/%251/send"), raw)
		claim, err := s.store.Tasks.Receipts.ClaimReceipt(context.Background(), key, digest, store.ReceiptPolicy{Window: 2 * time.Hour}, time.Now())
		if err != nil || claim.Outcome != store.ReceiptNew {
			t.Fatalf("seed ClaimReceipt: %+v %v", claim, err)
		}
		go func() {
			time.Sleep(550 * time.Millisecond)
			_ = s.store.Tasks.Receipts.CompleteReceipt(context.Background(), key, store.ReceiptAnswer{
				Status: http.StatusOK,
				Body:   []byte(`{"ok":true,"id":"%1","action":"typed"}`),
			})
		}()

		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/sessions/%251/send", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "slow-replay-key")
		req.Header.Set("Authorization", "Bearer "+token)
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
		if receiptMS := intCoreParseStageMS(t, detail, "receipt"); receiptMS < 500 {
			t.Fatalf("expected receipt>=500ms in %q", detail)
		}
		if bodyMS := intCoreParseStageMS(t, detail, "body"); bodyMS > 100 {
			t.Fatalf("expected body<=100ms in %q", detail)
		}
	})

	t.Run("receipt wait then cancel attributes time to receipt", func(t *testing.T) {
		s, rt, handler, id, token := newSendHarness(t)
		raw := []byte(`{"text":"hello"}`)
		key := store.ReceiptKey{Scope: "sessions", Actor: id, Key: "slow-cancel-key"}
		digest := httptransport.RequestDigest([]byte(http.MethodPost), []byte("/v1/sessions/%251/send"), raw)
		claim, err := s.store.Tasks.Receipts.ClaimReceipt(context.Background(), key, digest, store.ReceiptPolicy{Window: 2 * time.Hour}, time.Now())
		if err != nil || claim.Outcome != store.ReceiptNew {
			t.Fatalf("seed ClaimReceipt: %+v %v", claim, err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 550*time.Millisecond)
		defer cancel()
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/sessions/%251/send", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "slow-cancel-key")
		req.Header.Set("Authorization", "Bearer "+token)
		req = req.WithContext(ctx)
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
		if receiptMS := intCoreParseStageMS(t, detail, "receipt"); receiptMS < 500 {
			t.Fatalf("expected receipt>=500ms in %q", detail)
		}
		if !strings.Contains(detail, "cg=0ms finish=0ms") {
			t.Fatalf("expected separate cg and finish stages in %q", detail)
		}
	})
}
