package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/apiperfstore"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/apiperformance"
)

// apiPerformanceCounter is a Server whose route statistics feed a running
// API performance recorder; GET /v1/api-performance itself is tested in
// internal/daemon/observability.
func apiPerformanceCounter(t *testing.T) *Server {
	t.Helper()
	s := &Server{cfg: config.Config{Dir: t.TempDir(), Port: 7757}, version: "synthetic-api-performance", apiPerfStore: apiperfstore.Open}
	ctx, cancel := context.WithCancel(context.Background())
	stop := s.StartAPIPerformance(ctx)
	t.Cleanup(func() { cancel(); stop() })
	return s
}

func TestAPIPerformanceCountsFullHandlerTimeAndSanitizesRoutes(t *testing.T) {
	s := apiPerformanceCounter(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/sessions/", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200); time.Sleep(12 * time.Millisecond) })
	mux.HandleFunc("/v1/project-assistants/", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) })
	mux.HandleFunc("/v1/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		time.Sleep(3 * time.Millisecond)
	})
	h := s.routeStatsTable().countRoutes(mux, mux)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "http://127.0.0.1/v1/sessions/private-session/info?token=private-token", nil))
	for _, query := range []string{"mode=snapshot", "mode=history", "mode=events", "mode=permissions", "mode=traces", "mode=detail", "mode=private-mode", "mode=snapshot&mode=events", "cursor=private-cursor"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "http://127.0.0.1/v1/project-assistants/private-bot/view?"+query, nil))
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "http://127.0.0.1/v1/events", nil))
	rt := s.routeStatsTable().performance.Load()
	var v apiperformance.Reading
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		var err error
		v, err = rt.Query(context.Background(), 1, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		var completed uint64
		for _, p := range v.RecentMinutes {
			completed += p.Totals.Completed
		}
		if completed == 11 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	var sum apiperformance.Totals
	for _, p := range v.RecentMinutes {
		sum.Completed += p.Totals.Completed
		sum.Finite.Count += p.Totals.Finite.Count
		if p.Totals.Finite.MaxMS > sum.Finite.MaxMS {
			sum.Finite.MaxMS = p.Totals.Finite.MaxMS
		}
		sum.StreamLifetime.Count += p.Totals.StreamLifetime.Count
	}
	if sum.Completed != 11 || sum.Finite.Count != 10 || sum.StreamLifetime.Count != 1 || sum.Finite.MaxMS < 10 {
		t.Fatalf("wall time/stream isolation: %+v", sum)
	}
	payload, _ := json.Marshal(v)
	if !strings.Contains(string(payload), "GET /v1/sessions/:id/info") {
		t.Fatal("the test did not reach route summaries")
	}
	botCounts := map[string]uint64{}
	const prefix = "GET /v1/project-assistants/:id/view "
	for _, row := range v.RecentSlowRoutes {
		if mode, ok := strings.CutPrefix(row.Route, prefix); ok {
			botCounts[mode] = row.Totals.Status4xx
		}
	}
	for _, mode := range []string{"snapshot", "history", "events", "permissions", "traces", "detail"} {
		if botCounts["["+mode+"]"] != 1 {
			t.Fatalf("missing independent %s counter: %v", mode, botCounts)
		}
	}
	if len(botCounts) != 7 || botCounts["[unclassified]"] != 3 {
		t.Fatalf("malformed modes did not share one safe bucket: %v", botCounts)
	}
	if strings.Contains(string(payload), "private-session") || strings.Contains(string(payload), "private-token") || strings.Contains(string(payload), "private-bot") || strings.Contains(string(payload), "private-cursor") || strings.Contains(string(payload), "private-mode") {
		t.Fatal("raw request data reached API history")
	}
	// Cumulative diagnostic counters still use their existing contract.
	reading := s.routeStatsTable().reading()
	if len(reading.Routes) != 9 || reading.Overflow != 0 {
		t.Fatalf("cumulative contract changed: %+v", reading)
	}
}

func TestAPIPerformanceCountsPanicsAndInformationalHeaders(t *testing.T) {
	s := apiPerformanceCounter(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/panic", func(w http.ResponseWriter, r *http.Request) { panic("synthetic panic") })
	mux.HandleFunc("/early", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(103); w.WriteHeader(503) })
	h := s.routeStatsTable().countRoutes(mux, mux)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("wrapper swallowed a handler panic")
			}
		}()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "http://127.0.0.1/panic", nil))
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "http://127.0.0.1/early", nil))
	rt := s.routeStatsTable().performance.Load()
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		v, err := rt.Query(context.Background(), 1, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		var completed, failures uint64
		for _, p := range v.RecentMinutes {
			completed += p.Totals.Completed
			failures += p.Totals.Status5xx
		}
		if completed == 2 {
			if failures != 2 {
				t.Fatalf("panic/103 responses classified as success: %d", failures)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("missing completions")
}

func TestAPIPerformanceCountsCancelled500Separately(t *testing.T) {
	s := apiPerformanceCounter(t)
	mux := http.NewServeMux()
	ctx, cancel := context.WithCancel(context.Background())
	mux.HandleFunc("/v1/cancel", func(w http.ResponseWriter, r *http.Request) { cancel(); w.WriteHeader(500) })
	h := s.routeStatsTable().countRoutes(mux, mux)
	r := httptest.NewRequest("GET", "http://127.0.0.1/v1/cancel", nil).WithContext(ctx)
	h.ServeHTTP(httptest.NewRecorder(), r)
	rt := s.routeStatsTable().performance.Load()
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		v, err := rt.Query(context.Background(), 1, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range v.RecentMinutes {
			if p.Totals.Completed > 0 {
				if p.Totals.Cancelled != 1 || p.Totals.Status5xx != 0 {
					t.Fatalf("cancelled 500: %+v", p.Totals)
				}
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("completion never reached the worker")
}
